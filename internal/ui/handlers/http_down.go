package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type downRequest struct{}

func handleDownInstance() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := registry.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, upBodyMax)
		var req downRequest
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil && err != io.EOF {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid request body",
				"the body should be empty or {}")
			return
		}

		if jobs.Active(name) {
			httpjson.WriteErrorWithCode(w, http.StatusConflict,
				"INSTANCE_CREATING",
				"instance "+name+" is being created — cancel the bring-up first",
				"call DELETE /api/instances/"+name+"/up to cancel, then retry")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), downTimeout)
		defer cancel()

		var outBuf, errBuf bytes.Buffer
		exit := localnet.RunDown(ctx, &outBuf, &errBuf, &localnet.DownOptions{
			Name: name,
		})

		if exit == exitcode.ExitSuccess {
			log.Printf("down instance %q: ok", name)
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
		cause := errBuf.String()
		if cause == "" {
			cause = "down failed with exit code " + strconv.FormatUint(uint64(exit), 10)
		}
		log.Printf("down instance %q: exit=%d err=%s", name, exit, cause)
		httpjson.WriteErrorWithCode(w, status,
			"DOWN_FAILED",
			"failed to stop "+name+": "+firstNonWarningLine(cause),
			"the docker compose down output is in the server log; "+
				"try `dpm localnet down "+name+"` from a terminal for full output")
	}
}
