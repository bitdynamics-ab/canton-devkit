package ledger

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

const (
	transactionsRequestTimeout = 15 * time.Second
	transactionsDefaultLimit   = 100
	transactionsMaxLimit       = 1000

	transactionsWindowSpan = 10_000
)

func handleTransactionsList(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}
	role := r.URL.Query().Get("role")
	if role == "" {
		role = "app-provider"
	}
	if !darops.IsRole(role) {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest,
			"invalid role: "+role,
			"role must be one of app-user, app-provider, sv")
		return
	}
	limit := transactionsDefaultLimit
	if s := r.URL.Query().Get("limit"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			if n > transactionsMaxLimit {
				n = transactionsMaxLimit
			}
			limit = n
		}
	}

	reqParties := splitCSV(r.URL.Query()["party"])
	reqTemplates := splitCSV(r.URL.Query()["template"])
	if _, err := ledger.BuildTemplateFilters(reqTemplates); err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest,
			"invalid template filter: "+err.Error(),
			"template accepts #pkg-name:Module:Entity (package-name reference) or <pkg-id>:Module:Entity (exact pin)")
		return
	}
	fromOff, fromSet, ferr := parseOffsetParam(r.URL.Query().Get("from"))
	if ferr != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest,
			"invalid from: "+ferr.Error())
		return
	}
	toOff, toSet, terr := parseOffsetParam(r.URL.Query().Get("to"))
	if terr != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest,
			"invalid to: "+terr.Error())
		return
	}

	state, err := registry.Read(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			httpjson.WriteErrorWithCode(w, http.StatusNotFound,
				httpjson.ErrCodeNotFound,
				"instance "+name+" not registered")
			return
		}
		httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
		return
	}
	portKey := "participant_ledger_" + role
	ledgerPort, hasPort := state.Ports[portKey]
	if !hasPort || ledgerPort == 0 {
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
			"PARTICIPANT_PORT_NOT_RECORDED",
			"instance "+name+" was started before participant ports were recorded",
			"restart the instance to capture all Canton API ports")
		return
	}
	cred, hasCred := state.Credentials[role]
	if !hasCred {
		httpjson.WriteError(w, http.StatusInternalServerError,
			"no JWT recorded for role "+role,
			fmt.Errorf("missing credential for role %q", role))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), transactionsRequestTimeout)
	defer cancel()

	client, err := ledger.Dial(ctx, ledger.DialOptions{
		Endpoint:  "localhost:" + strconv.Itoa(ledgerPort),
		Token:     ledger.StaticToken(cred.JWT),
		PlainText: true,
	})
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "dial canton ledger", err)
		return
	}
	defer func() { _ = client.Close() }()

	effParties := reqParties
	if len(reqParties) == 0 {
		resolved, err := client.ResolveActAndReadParties(ctx)
		if err != nil {
			if isPermissionDenied(err) {
				httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
					"EXPLORER_NEEDS_PARTY_JWT",
					"participant denied user-rights lookup",
					"the JWT's user has no party-rights — grant actAs/readAs via UserManagementService")
				return
			}
			httpjson.WriteError(w, http.StatusBadGateway, "resolve party rights", err)
			return
		}
		if len(resolved) == 0 {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
				"EXPLORER_NEEDS_PARTY_JWT",
				"this JWT has no party-rights",
				"grant actAs/readAs rights to the user via UserManagementService")
			return
		}
		effParties = resolved
	}
	end, err := client.LedgerEnd(ctx)
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "ledger end probe", err)
		return
	}

	endInc := end.Offset
	if toSet {
		endInc = toOff
	}
	var beginExclusive int64
	if fromSet {
		beginExclusive = fromOff
	} else {
		beginExclusive = endInc - transactionsWindowSpan
		if beginExclusive < 0 {
			beginExclusive = 0
		}
	}
	if beginExclusive > endInc {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest,
			fmt.Sprintf("from %d must be <= to %d", beginExclusive, endInc))
		return
	}

	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	stream, err := client.Updates(streamCtx, ledger.UpdatesRequest{
		BeginExclusive: beginExclusive,
		EndInclusive:   &endInc,

		UpdateFormat: ledger.BuildUpdateFormat(effParties, reqTemplates, true,
			lapiv2.TransactionShape_TRANSACTION_SHAPE_ACS_DELTA),
	})
	if err != nil {
		if isPermissionDenied(err) {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
				"EXPLORER_NEEDS_PARTY_JWT",
				"participant denied the updates stream",
				"the JWT's party rights don't grant read access — see ")
			return
		}
		httpjson.WriteError(w, http.StatusBadGateway, "open updates stream", err)
		return
	}

	streamCap := 100 * limit
	if streamCap < 10_000 {
		streamCap = 10_000
	}
	buf := make([]apitypes.TransactionRow, limit)
	head, count := 0, 0
	processed := 0

	windowTruncated := false
	for item := range stream {
		if err := streamCtx.Err(); err != nil {
			windowTruncated = true
			break
		}
		if item.Err != nil {
			if errors.Is(item.Err, io.EOF) {
				break
			}

			if errors.Is(item.Err, context.Canceled) || errors.Is(item.Err, context.DeadlineExceeded) {
				windowTruncated = true
				break
			}
			if isPermissionDenied(item.Err) {
				httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
					"EXPLORER_NEEDS_PARTY_JWT",
					"participant denied mid-stream",
					"the JWT's party rights don't grant read access")
				return
			}
			httpjson.WriteError(w, http.StatusBadGateway, "updates stream", item.Err)
			return
		}
		if row := projectUpdate(item.Value); row != nil {
			buf[head] = *row
			head = (head + 1) % limit
			if count < limit {
				count++
			}
		}
		processed++
		if processed >= streamCap {
			windowTruncated = true
			cancelStream()
			break
		}
	}

	rows := make([]apitypes.TransactionRow, 0, count)
	start := (head - count + limit) % limit
	for i := 0; i < count; i++ {
		rows = append(rows, buf[(start+i)%limit])
	}

	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}

	httpjson.WriteJSON(w, http.StatusOK, apitypes.TransactionsListResponse{
		SchemaVersion:   apitypes.SchemaVersion,
		Instance:        name,
		Role:            role,
		LedgerEnd:       endInc,
		Transactions:    rows,
		Count:           len(rows),
		ScannedFrom:     beginExclusive,
		WindowTruncated: windowTruncated,
	})
}

func eventKindAbbrev(k ledger.EventKind) string {
	switch k {
	case ledger.EventCreated:
		return "create"
	case ledger.EventArchived:
		return "archive"
	case ledger.EventExercised:
		return "exercise"
	default:
		return string(k)
	}
}

func projectUpdate(resp *lapiv2.GetUpdatesResponse) *apitypes.TransactionRow {
	if resp == nil {
		return nil
	}
	if t := resp.GetTransaction(); t != nil {
		summaries := ledger.ProjectTransactionEvents(t)
		events := make([]apitypes.TransactionEvent, 0, len(summaries))
		for _, s := range summaries {
			events = append(events, apitypes.TransactionEvent{
				Kind:       eventKindAbbrev(s.Kind),
				ContractID: s.ContractID,
				Template:   s.TemplateID,
				Witnesses:  s.Witnesses,
			})
		}
		row := apitypes.TransactionRow{
			Kind:         "transaction",
			Offset:       t.GetOffset(),
			UpdateID:     t.GetUpdateId(),
			WorkflowID:   t.GetWorkflowId(),
			CommandID:    t.GetCommandId(),
			Synchronizer: t.GetSynchronizerId(),
			EventCount:   len(events),
			Events:       events,
		}
		if t.GetRecordTime() != nil {
			row.RecordTime = t.GetRecordTime().AsTime().Format(time.RFC3339Nano)
		}
		return &row
	}
	if rs := resp.GetReassignment(); rs != nil {
		row := apitypes.TransactionRow{
			Kind:       "reassignment",
			Offset:     rs.GetOffset(),
			UpdateID:   rs.GetUpdateId(),
			WorkflowID: rs.GetWorkflowId(),
			CommandID:  rs.GetCommandId(),
		}
		if rs.GetRecordTime() != nil {
			row.RecordTime = rs.GetRecordTime().AsTime().Format(time.RFC3339Nano)
		}
		return &row
	}
	if tp := resp.GetTopologyTransaction(); tp != nil {
		row := apitypes.TransactionRow{
			Kind:     "topology",
			Offset:   tp.GetOffset(),
			UpdateID: tp.GetUpdateId(),
		}
		if tp.GetRecordTime() != nil {
			row.RecordTime = tp.GetRecordTime().AsTime().Format(time.RFC3339Nano)
		}
		return &row
	}

	return nil
}

func splitCSV(vals []string) []string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func parseOffsetParam(s string) (int64, bool, error) {
	if s == "" {
		return 0, false, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("%q is not an integer offset", s)
	}
	if n < 0 {
		return 0, false, fmt.Errorf("offset must be >= 0, got %d", n)
	}
	return n, true, nil
}
