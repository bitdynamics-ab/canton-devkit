package token

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
)

func handlePendingTransfersList(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		instance, err := instanceFromQuery(r)
		if err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
			return
		}
		role, ok := roleFromQuery(w, r, instance)
		if !ok {
			return
		}
		ep, ok := liveEndpoint(w, r, deps, instance, role)
		if !ok {
			return
		}
		if ep == "" {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable, "PARTICIPANT_PORT_NOT_RECORDED",
				"no live ledger endpoint for instance "+instance+" — restart it so ports are captured")
			return
		}
		rows, truncated, err := RunListPendingTransfers(r.Context(), ListPendingTransfersOptions{
			Instance: instance,
			Party:    r.URL.Query().Get("party"),
			Role:     role,
			Insecure: true,
			Endpoint: ep,
		})
		if err != nil {
			mapTokenError(w, err, "transfers")
			return
		}
		if rows == nil {
			rows = []types.TransferSummary{}
		}
		httpjson.WriteJSON(w, http.StatusOK, types.PendingTransfersResponse{
			SchemaVersion:    types.SchemaVersion,
			ResolvedEndpoint: types.ResolvedEndpoint{Endpoint: ep, Role: role, Validator: role},
			PendingTransfers: rows,
			Truncated:        truncated,
			Aliases:          aliasMap(instance),
		})
	}
}
