package handlers

import (
	"bytes"
	"context"
	"net/http"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func handlePauseInstance(pause bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := registry.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), downTimeout)
		defer cancel()

		var outBuf, errBuf bytes.Buffer
		opts := &localnet.PauseOptions{Name: name}
		var exit int
		if pause {
			exit = localnet.RunPause(ctx, &outBuf, &errBuf, opts)
		} else {
			exit = localnet.RunResume(ctx, &outBuf, &errBuf, opts)
		}
		if exit == exitcode.ExitSuccess {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		status := http.StatusInternalServerError
		switch exit {
		case exitcode.ExitUserError:
			status = http.StatusBadRequest
		case exitcode.ExitTimeout:
			status = http.StatusRequestTimeout
		}
		cause := firstNonWarningLine(errBuf.String())
		if cause == "" {
			cause = "operation failed with exit code " + strconv.FormatUint(uint64(exit), 10)
		}
		httpjson.WriteErrorWithCode(w, status, "PAUSE_FAILED", cause)
	}
}
