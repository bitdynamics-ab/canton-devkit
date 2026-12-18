package doctor

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

func Mount(mux *http.ServeMux, deps Deps) {
	mux.HandleFunc("GET /api/doctor", handleDoctor(deps))
	mux.HandleFunc("GET /api/preflight", handlePreflight)
}

const doctorTimeout = 30 * time.Second

func handleDoctor(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		version := r.URL.Query().Get("version")
		if version == "" {
			version = "latest"
		}
		if _, err := splice.Resolve(version); err != nil {
			if errors.Is(err, splice.ErrUncuratedTag) {
				httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
					httpjson.ErrCodeInvalidRequest,
					"unknown splice version: "+version,
					"call GET /api/splice/versions for the curated list")
				return
			}
			httpjson.WriteError(w, http.StatusBadRequest, "resolve splice version", err)
			return
		}

		portBase := 0
		if raw := r.URL.Query().Get("port_base"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil {
				httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
					httpjson.ErrCodeInvalidRequest,
					"port_base must be an integer: "+raw,
					"pass a numeric ?port_base= (the host port block that up --port-base N would claim)")
				return
			}
			portBase = n
		}

		ctx, cancel := context.WithTimeout(r.Context(), doctorTimeout)
		defer cancel()

		report, err := doctorCollectFn(ctx, deps, doctorOptions{
			Version:  version,
			PortBase: portBase,
		})
		if err != nil {
			httpjson.WriteError(w, http.StatusInternalServerError, "run doctor checks", err)
			return
		}
		httpjson.WriteJSON(w, http.StatusOK, asDoctorReport(report))
	}
}

func asDoctorReport(report types.PreflightReport) types.PreflightReport {
	if report.OK && !hasWarnings(report) {
		report.Summary = "All checks passed — host is ready for `localnet up`"
	}
	return report
}

func hasWarnings(report types.PreflightReport) bool {
	for _, sec := range report.Sections {
		for _, c := range sec.Checks {
			if c.Result == "warn" {
				return true
			}
		}
	}
	return false
}
