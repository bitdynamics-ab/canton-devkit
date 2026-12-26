package lifecycle

import (
	"log"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func handleCancelUp(hub *stream.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := registry.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
			return
		}

		if !jobs.Active(name) {
			httpjson.WriteErrorWithCode(w, http.StatusNotFound,
				httpjson.ErrCodeNotFound,
				"no in-flight create job for "+name,
				"the up may have already finished — refresh the instance list to check")
			return
		}

		progress.PublishCancelled(hub, name, upOperation.Name, "user requested via DELETE")

		jobs.Cancel(name)

		log.Printf("cancel instance %q via DELETE", name)
		w.WriteHeader(http.StatusNoContent)
	}
}
