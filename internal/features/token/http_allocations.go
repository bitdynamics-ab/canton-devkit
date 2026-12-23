package token

import (
	"context"
	"io"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
)

func handleTokenAllocate(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	var body struct {
		From               string `json:"from"`
		To                 string `json:"to"`
		Amount             string `json:"amount"`
		Executor           string `json:"executor"`
		SettlementDeadline string `json:"settlement_deadline"`
		Committed          bool   `json:"committed"`
	}
	if err := decodeJSON(r.Body, &body); err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role, ok := roleFromQuery(w, r, instance)
	if !ok {
		return
	}
	id, err := runTokenAllocate(r.Context(), nil, AllocationOptions{
		Instance:           instance,
		Instrument:         r.PathValue("symbol"),
		From:               body.From,
		To:                 body.To,
		Amount:             body.Amount,
		Executor:           body.Executor,
		SettlementDeadline: body.SettlementDeadline,
		Committed:          body.Committed,
		Endpoint:           liveLedgerEndpoint(instance, role),
		Role:               role,
		Insecure:           true,
	})
	if err != nil {
		mapTokenError(w, err, "allocate")
		return
	}
	httpjson.WriteJSON(w, http.StatusOK, map[string]any{
		"schema_version": types.SchemaVersion,
		"allocation_id":  id,
	})
}

func handleAllocationsList(w http.ResponseWriter, r *http.Request) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role, ok := roleFromQuery(w, r, instance)
	if !ok {
		return
	}
	ep := liveLedgerEndpoint(instance, role)
	if ep == "" {
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable, "PARTICIPANT_PORT_NOT_RECORDED",
			"no live ledger endpoint for instance "+instance+" — restart it so ports are captured")
		return
	}
	rows, err := RunListAllocations(r.Context(), ListAllocationsOptions{
		Instance: instance,
		Party:    r.URL.Query().Get("party"),
		Role:     role,
		Insecure: true,
		Endpoint: ep,
	})
	if err != nil {
		mapTokenError(w, err, "allocations")
		return
	}
	if rows == nil {
		rows = []types.AllocationSummary{}
	}
	httpjson.WriteJSON(w, http.StatusOK, types.AllocationsResponse{
		SchemaVersion:    types.SchemaVersion,
		ResolvedEndpoint: types.ResolvedEndpoint{Endpoint: ep, Role: role, Participant: role},
		Allocations:      rows,
		Aliases:          aliasMap(instance),
	})
}

func handleAllocationWithdraw(w http.ResponseWriter, r *http.Request) {
	runAllocationActionHandler(w, r, RunAllocationWithdraw, "withdraw")
}

func handleAllocationCancel(w http.ResponseWriter, r *http.Request) {
	runAllocationActionHandler(w, r, RunAllocationCancel, "cancel")
}

func runAllocationActionHandler(
	w http.ResponseWriter, r *http.Request,
	run func(context.Context, io.Writer, AllocationActionOptions) error,
	op string,
) {
	instance, err := instanceFromQuery(r)
	if err != nil {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
		return
	}
	role, ok := roleFromQuery(w, r, instance)
	if !ok {
		return
	}
	err = run(r.Context(), nil, AllocationActionOptions{
		Instance:     instance,
		AllocationID: r.PathValue("id"),
		Party:        r.URL.Query().Get("party"),
		Endpoint:     liveLedgerEndpoint(instance, role),
		Role:         role,
		Insecure:     true,
	})
	mapTokenError(w, err, op)
}

var runTokenAllocate = RunAllocate
