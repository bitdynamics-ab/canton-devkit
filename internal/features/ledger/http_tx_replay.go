package ledger

import (
	"context"
	"net/http"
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

func handleTxReplay(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}
	updateID := r.PathValue("update_id")
	if updateID == "" {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest, "update_id is required")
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

	reqParties := splitCSV(r.URL.Query()["party"])

	endpoint, tok, ok := resolveLedgerForRole(w, name, role)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), transactionsRequestTimeout)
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

	effParties := reqParties
	if len(effParties) == 0 {
		resolved, err := client.ResolveActAndReadParties(ctx)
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
		if len(resolved) == 0 {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
				"EXPLORER_NEEDS_PARTY_JWT",
				"this JWT has no party-rights",
				"grant actAs/readAs rights to the user via UserManagementService")
			return
		}
		effParties = resolved
	}

	uf := ledger.BuildUpdateFormat(effParties, nil, true,
		lapiv2.TransactionShape_TRANSACTION_SHAPE_LEDGER_EFFECTS)

	resp, err := client.UpdateById(ctx, &lapiv2.GetUpdateByIdRequest{
		UpdateId:     updateID,
		UpdateFormat: uf,
	})
	if err != nil {
		if s, ok := status.FromError(err); ok && s.Code() == codes.NotFound {
			httpjson.WriteErrorWithCode(w, http.StatusNotFound,
				httpjson.ErrCodeNotFound,
				"transaction not visible to this party set")
			return
		}
		if isPermissionDenied(err) {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
				"EXPLORER_NEEDS_PARTY_JWT",
				"participant denied the update lookup",
				"the JWT's party rights don't grant read access")
			return
		}
		httpjson.WriteError(w, http.StatusBadGateway, "update by id", err)
		return
	}
	txn := resp.GetTransaction()
	if txn == nil {
		httpjson.WriteErrorWithCode(w, http.StatusNotFound,
			httpjson.ErrCodeNotFound,
			"no transaction at the requested update id")
		return
	}

	events := projectReplayRows(txn)
	out := apitypes.TxReplayResponse{
		SchemaVersion: apitypes.SchemaVersion,
		Instance:      name,
		Parties:       effParties,
		UpdateID:      txn.GetUpdateId(),
		Offset:        txn.GetOffset(),
		WorkflowID:    txn.GetWorkflowId(),
		EventCount:    len(events),
		Events:        events,
	}
	if txn.GetEffectiveAt() != nil {
		out.EffectiveAt = txn.GetEffectiveAt().AsTime().Format(time.RFC3339)
	}
	httpjson.WriteJSON(w, http.StatusOK, out)
}

func projectReplayRows(txn *lapiv2.Transaction) []apitypes.TxReplayEvent {
	summaries := ledger.ProjectReplayEvents(txn)
	rows := make([]apitypes.TxReplayEvent, 0, len(summaries))
	for _, s := range summaries {
		rows = append(rows, apitypes.TxReplayEvent{
			Kind:          string(s.Kind),
			NodeID:        s.NodeID,
			ContractID:    s.ContractID,
			TemplateID:    s.TemplateID,
			Choice:        s.Choice,
			ActingParties: s.ActingParties,
			Consuming:     s.Consuming,
			Signatories:   s.Signatories,
			Observers:     s.Observers,
		})
	}
	return rows
}
