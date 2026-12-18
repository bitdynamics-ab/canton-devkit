package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	apitypes "github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func isPermissionDenied(err error) bool {
	s, ok := status.FromError(err)
	return ok && s.Code() == codes.PermissionDenied
}

const (
	contractsRequestTimeout = 12 * time.Second
	contractsDefaultLimit   = 100
	contractsMaxLimit       = 1000
)

func Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/instances/{name}/contracts", handleContractsList)
	mux.HandleFunc("GET /api/instances/{name}/contracts/stream", handleContractsStream)
	mux.HandleFunc("GET /api/instances/{name}/contracts/{contract_id}", handleContractDetail)
	mux.HandleFunc("GET /api/instances/{name}/transactions", handleTransactionsList)
	mux.HandleFunc("GET /api/instances/{name}/transactions/{update_id}/replay", handleTxReplay)
}

const (
	maxStreamEvents = 10_000

	contractsStreamHeartbeat = 25 * time.Second
)

func handleContractsList(w http.ResponseWriter, r *http.Request) {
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
	limit := contractsDefaultLimit
	if s := r.URL.Query().Get("limit"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			if n > contractsMaxLimit {
				n = contractsMaxLimit
			}
			limit = n
		}
	}

	endpoint, tok, ok := resolveLedgerForRole(w, name, role)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), contractsRequestTimeout)
	defer cancel()

	client, err := ledger.Dial(ctx, ledger.DialOptions{
		Endpoint:  endpoint,
		Token:     tok,
		PlainText: true,
	})
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "dial canton ledger", err)
		return
	}
	defer func() { _ = client.Close() }()

	end, err := client.LedgerEnd(ctx)
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "ledger end probe", err)
		return
	}

	parties, err := client.ResolveActAndReadParties(ctx)
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "resolve user rights", err)
		return
	}
	if len(parties) == 0 {
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
			"EXPLORER_NEEDS_PARTY_JWT",
			"this JWT has no party-rights",
			"grant actAs/readAs rights to the user via UserManagementService, "+
				"or use a party-id JWT")
		return
	}
	byParty := make(map[string]*lapiv2.Filters, len(parties))
	for _, p := range parties {
		byParty[p] = &lapiv2.Filters{}
	}

	stream, err := client.ActiveContracts(ctx, ledger.ActiveContractsRequest{
		ActiveAtOffset: end.Offset,
		EventFormat: &lapiv2.EventFormat{
			FiltersByParty: byParty,
			Verbose:        true,
		},
	})
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "open ACS stream", err)
		return
	}

	rows := make([]apitypes.ContractRow, 0, limit)
	truncated := false
	for item := range stream {
		if item.Err != nil {
			if errors.Is(item.Err, io.EOF) {
				break
			}

			if isPermissionDenied(item.Err) {
				httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
					"EXPLORER_NEEDS_PARTY_JWT",
					"this JWT doesn't have party-rights to read the ACS",
					"Splice LocalNet signs user-id tokens by default; the "+
						"explorer's per-party filter needs party rights resolved "+
						"via UserManagementService.")
				return
			}
			httpjson.WriteError(w, http.StatusBadGateway, "ACS stream", item.Err)
			return
		}
		if len(rows) >= limit {
			truncated = true
			break
		}

		ac := item.Value.GetActiveContract()
		if ac == nil || ac.CreatedEvent == nil {
			continue
		}
		ev := ac.CreatedEvent

		sigs := ev.GetSignatories()
		if sigs == nil {
			sigs = []string{}
		}
		obs := ev.GetObservers()
		if obs == nil {
			obs = []string{}
		}
		row := apitypes.ContractRow{
			ContractID:     ev.GetContractId(),
			TemplateID:     formatTemplateID(ev.TemplateId),
			Signatories:    sigs,
			Observers:      obs,
			PackageName:    ev.GetPackageName(),
			PackageVersion: "",
		}
		if ev.CreatedAt != nil {
			row.CreatedAt = ev.CreatedAt.AsTime().Format(time.RFC3339)
		}
		if ev.CreateArguments != nil {
			row.Payload = recordToMap(ev.CreateArguments)
		}
		rows = append(rows, row)
	}

	httpjson.WriteJSON(w, http.StatusOK, apitypes.ContractsListResponse{
		SchemaVersion: apitypes.SchemaVersion,
		Instance:      name,
		Role:          role,
		LedgerEnd:     end.Offset,
		Contracts:     rows,
		Truncated:     truncated,
		Limit:         limit,
	})
}

func resolveLedgerForRole(w http.ResponseWriter, name, role string) (endpoint string, tok ledger.TokenSource, ok bool) {
	state, err := registry.Read(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			httpjson.WriteErrorWithCode(w, http.StatusNotFound,
				httpjson.ErrCodeNotFound,
				"instance "+name+" not registered")
			return "", nil, false
		}
		httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
		return "", nil, false
	}
	portKey := "participant_ledger_" + role
	ledgerPort, hasPort := state.Ports[portKey]
	if !hasPort || ledgerPort == 0 {
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
			"PARTICIPANT_PORT_NOT_RECORDED",
			"instance "+name+" was started before participant ports were recorded",
			"restart the instance with `dpm localnet down "+name+
				"` followed by `dpm localnet up "+name+
				"` — the new up flow captures all Canton API ports")
		return "", nil, false
	}
	cred, hasCred := state.Credentials[role]
	if !hasCred {
		httpjson.WriteError(w, http.StatusInternalServerError,
			"no JWT recorded for role "+role,
			fmt.Errorf("missing credential for role %q", role))
		return "", nil, false
	}
	return "localhost:" + strconv.Itoa(ledgerPort), ledger.StaticToken(cred.JWT), true
}

type streamEventFrame struct {
	Event       string   `json:"event"`
	ContractID  string   `json:"contract_id,omitempty"`
	Template    string   `json:"template,omitempty"`
	Signatories []string `json:"signatories,omitempty"`
	Observers   []string `json:"observers,omitempty"`
	Offset      int64    `json:"offset,omitempty"`
	At          int64    `json:"at,omitempty"`
	UpdateID    string   `json:"update_id,omitempty"`
	Reason      string   `json:"reason,omitempty"`
}

func handleContractsStream(w http.ResponseWriter, r *http.Request) {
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

	var sinceParsed int64
	var sincePresent bool
	if rawSince := r.URL.Query().Get("since"); rawSince != "" {
		v, err := strconv.ParseInt(rawSince, 10, 64)
		if err != nil || v < 0 {
			httpjson.WriteError(w, http.StatusBadRequest, "invalid since",
				fmt.Errorf("since must be a non-negative integer offset"))
			return
		}
		sinceParsed = v
		sincePresent = true
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		httpjson.WriteError(w, http.StatusInternalServerError,
			"streaming unsupported", fmt.Errorf("ResponseWriter is not http.Flusher"))
		return
	}

	endpoint, tok, ok := resolveLedgerForRole(w, name, role)
	if !ok {
		return
	}

	setupCtx, cancelSetup := context.WithTimeout(r.Context(), contractsRequestTimeout)
	defer cancelSetup()

	client, err := ledger.Dial(setupCtx, ledger.DialOptions{
		Endpoint:  endpoint,
		Token:     tok,
		PlainText: true,
	})
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "dial canton ledger", err)
		return
	}
	defer func() { _ = client.Close() }()

	parties, err := client.ResolveActAndReadParties(setupCtx)
	if err != nil {
		if isPermissionDenied(err) {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
				"EXPLORER_NEEDS_PARTY_JWT",
				"participant denied user-rights lookup",
				"grant actAs/readAs via UserManagementService")
			return
		}
		httpjson.WriteError(w, http.StatusBadGateway, "resolve user rights", err)
		return
	}
	if len(parties) == 0 {
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
			"EXPLORER_NEEDS_PARTY_JWT",
			"this JWT has no party-rights",
			"grant actAs/readAs rights to the user via UserManagementService")
		return
	}
	byParty := make(map[string]*lapiv2.Filters, len(parties))
	for _, p := range parties {
		byParty[p] = &lapiv2.Filters{}
	}

	var beginExclusive int64
	if sincePresent {
		beginExclusive = sinceParsed
	} else {
		end, err := client.LedgerEnd(setupCtx)
		if err != nil {
			httpjson.WriteError(w, http.StatusBadGateway, "ledger end probe", err)
			return
		}
		beginExclusive = end.Offset
	}

	streamCtx, cancelStream := context.WithCancel(r.Context())
	defer cancelStream()

	updates, err := client.Updates(streamCtx, ledger.UpdatesRequest{
		BeginExclusive: beginExclusive,

		UpdateFormat: &lapiv2.UpdateFormat{
			IncludeTransactions: &lapiv2.TransactionFormat{
				EventFormat: &lapiv2.EventFormat{
					FiltersByParty: byParty,
					Verbose:        false,
				},
				TransactionShape: lapiv2.TransactionShape_TRANSACTION_SHAPE_ACS_DELTA,
			},
		},
	})
	if err != nil {
		if isPermissionDenied(err) {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
				"EXPLORER_NEEDS_PARTY_JWT",
				"participant denied the updates stream",
				"the JWT's party rights don't grant read access")
			return
		}
		httpjson.WriteError(w, http.StatusBadGateway, "open updates stream", err)
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	heartbeat := time.NewTicker(contractsStreamHeartbeat)
	defer heartbeat.Stop()

	emitted := 0

	emit := func(p streamEventFrame) bool {
		buf, err := json.Marshal(p)
		if err != nil {
			return true
		}
		_, _ = fmt.Fprintf(w, "event: contracts\ndata: %s\n\n", buf)
		flusher.Flush()
		emitted++
		return emitted < maxStreamEvents
	}

	for {
		select {
		case <-streamCtx.Done():
			return
		case <-heartbeat.C:
			_, _ = w.Write([]byte(": keepalive\n\n"))
			flusher.Flush()
		case item, ok := <-updates:
			if !ok {
				return
			}
			if item.Err != nil {
				if errors.Is(item.Err, io.EOF) ||
					errors.Is(item.Err, context.Canceled) ||
					errors.Is(item.Err, context.DeadlineExceeded) {
					return
				}

				_, _ = fmt.Fprintf(w, "event: error\ndata: %q\n\n", item.Err.Error())
				flusher.Flush()
				return
			}
			cont := true
			projectStreamEvents(item.Value, func(p streamEventFrame) {
				if !cont {
					return
				}
				if !emit(p) {
					cont = false
				}
			})
			if !cont {
				_ = emitTruncated(w, flusher)
				return
			}
		}
	}
}

func emitTruncated(w http.ResponseWriter, flusher http.Flusher) error {
	buf, _ := json.Marshal(streamEventFrame{
		Event:  "truncated",
		Reason: fmt.Sprintf("stream cap of %d events reached", maxStreamEvents),
	})
	_, err := fmt.Fprintf(w, "event: contracts\ndata: %s\n\n", buf)
	flusher.Flush()
	return err
}

func projectStreamEvents(resp *lapiv2.GetUpdatesResponse, out func(streamEventFrame)) {
	if resp == nil {
		return
	}
	tx := resp.GetTransaction()
	if tx == nil {
		return
	}
	var atUnix int64
	if rt := tx.GetRecordTime(); rt != nil {
		atUnix = rt.AsTime().Unix()
	}
	for _, ev := range tx.GetEvents() {
		if c := ev.GetCreated(); c != nil {
			sigs := c.GetSignatories()
			if sigs == nil {
				sigs = []string{}
			}
			obs := c.GetObservers()
			if obs == nil {
				obs = []string{}
			}
			out(streamEventFrame{
				Event:       "created",
				ContractID:  c.GetContractId(),
				Template:    formatTemplateID(c.GetTemplateId()),
				Signatories: sigs,
				Observers:   obs,
				Offset:      tx.GetOffset(),
				At:          atUnix,
				UpdateID:    tx.GetUpdateId(),
			})
			continue
		}
		if a := ev.GetArchived(); a != nil {
			out(streamEventFrame{
				Event:      "archived",
				ContractID: a.GetContractId(),
				Template:   formatTemplateID(a.GetTemplateId()),
				Offset:     tx.GetOffset(),
				At:         atUnix,
				UpdateID:   tx.GetUpdateId(),
			})
		}
	}
}

func handleContractDetail(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}
	cid := r.PathValue("contract_id")
	if cid == "" {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest,
			"contract_id is required")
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

	endpoint, tok, ok := resolveLedgerForRole(w, name, role)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), contractsRequestTimeout)
	defer cancel()

	client, err := ledger.Dial(ctx, ledger.DialOptions{
		Endpoint:  endpoint,
		Token:     tok,
		PlainText: true,
	})
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "dial canton ledger", err)
		return
	}
	defer func() { _ = client.Close() }()

	parties, err := client.ResolveActAndReadParties(ctx)
	if err != nil {
		if isPermissionDenied(err) {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
				"EXPLORER_NEEDS_PARTY_JWT",
				"participant denied user-rights lookup",
				"grant actAs/readAs via UserManagementService")
			return
		}
		httpjson.WriteError(w, http.StatusBadGateway, "resolve user rights", err)
		return
	}
	if len(parties) == 0 {
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
			"EXPLORER_NEEDS_PARTY_JWT",
			"this JWT has no party-rights")
		return
	}
	byParty := make(map[string]*lapiv2.Filters, len(parties))
	for _, p := range parties {
		byParty[p] = &lapiv2.Filters{}
	}

	resp, err := client.EventsByContractId(ctx, &lapiv2.GetEventsByContractIdRequest{
		ContractId: cid,
		EventFormat: &lapiv2.EventFormat{
			FiltersByParty: byParty,
			Verbose:        true,
		},
	})
	if err != nil {
		if s, ok := status.FromError(err); ok && s.Code() == codes.NotFound {
			httpjson.WriteErrorWithCode(w, http.StatusNotFound,
				httpjson.ErrCodeNotFound,
				"contract not visible to this party set")
			return
		}
		if isPermissionDenied(err) {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
				"EXPLORER_NEEDS_PARTY_JWT",
				"participant denied events lookup")
			return
		}
		httpjson.WriteError(w, http.StatusBadGateway, "events by contract id", err)
		return
	}

	detail := apitypes.ContractDetail{
		ContractID:  cid,
		Signatories: []string{},
		Observers:   []string{},
	}
	if cev := resp.GetCreated(); cev != nil && cev.GetCreatedEvent() != nil {
		e := cev.GetCreatedEvent()
		detail.TemplateID = formatTemplateID(e.GetTemplateId())
		detail.PackageName = e.GetPackageName()
		if sigs := e.GetSignatories(); sigs != nil {
			detail.Signatories = sigs
		}
		if obs := e.GetObservers(); obs != nil {
			detail.Observers = obs
		}
		if e.CreatedAt != nil {
			detail.CreatedAt = e.CreatedAt.AsTime().Format(time.RFC3339)
		}
		detail.CreatedOffset = e.GetOffset()
		if e.CreateArguments != nil {
			detail.Payload = recordToMap(e.CreateArguments)
		}
	}
	if av := resp.GetArchived(); av != nil && av.GetArchivedEvent() != nil {
		ae := av.GetArchivedEvent()
		detail.Archived = true
		detail.ArchivedOffset = ae.GetOffset()

		if detail.TemplateID == "" {
			detail.TemplateID = formatTemplateID(ae.GetTemplateId())
		}
	}

	httpjson.WriteJSON(w, http.StatusOK, apitypes.ContractDetailResponse{
		SchemaVersion: apitypes.SchemaVersion,
		Instance:      name,
		Role:          role,
		Contract:      detail,
	})
}

func formatTemplateID(id *lapiv2.Identifier) string {
	if id == nil {
		return ""
	}
	return id.GetPackageId() + ":" + id.GetModuleName() + ":" + id.GetEntityName()
}

func recordToMap(r *lapiv2.Record) map[string]any {
	return ledger.RecordToMap(r)
}
