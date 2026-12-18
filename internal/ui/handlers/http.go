package handlers

import (
	"net/http"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

const upBodyMax = 4 << 10

const upJobTimeout = 30 * time.Minute

const progressBufferCap = 128

func MountInstances(mux *http.ServeMux, hub *stream.Hub) {
	mux.HandleFunc("GET /api/instances", handleList)
	mux.HandleFunc("GET /api/instances/{name}", handleDetail)
	if hub != nil {
		mux.HandleFunc("POST /api/instances", handleCreate(hub))
		mux.HandleFunc("GET /api/instances/{name}/events", handleInstanceEvents(hub))
		mux.HandleFunc("DELETE /api/instances/{name}/up", handleCancelUp(hub))
		mux.HandleFunc("DELETE /api/instances/{name}", handleRemoveInstance(hub))
		mux.HandleFunc("POST /api/instances/{name}/down", handleDownInstance())
		mux.HandleFunc("POST /api/instances/{name}/up", handleResumeInstance(hub))
		mux.HandleFunc("POST /api/instances/{name}/recreate", handleRecreateInstance(hub))
		mux.HandleFunc("POST /api/instances/{name}/observability", handleObservabilityToggle())
	} else {
		stub := func(w http.ResponseWriter, _ *http.Request) {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
				"SSE_DISABLED",
				"create-instance flow disabled (no event hub configured)",
				"start the server with the default config; --no-hub is a test seam")
		}
		mux.HandleFunc("POST /api/instances", stub)
		mux.HandleFunc("GET /api/instances/{name}/events", stub)
		mux.HandleFunc("DELETE /api/instances/{name}/up", stub)
		mux.HandleFunc("DELETE /api/instances/{name}", stub)
		mux.HandleFunc("POST /api/instances/{name}/down", stub)
		mux.HandleFunc("POST /api/instances/{name}/up", stub)
		mux.HandleFunc("POST /api/instances/{name}/recreate", stub)
	}
	mux.HandleFunc("GET /api/instances/{name}/containers", handleInstanceContainers())
	mux.HandleFunc("GET /api/instances/{name}/containers/{container}/logs", handleContainerLogs())
	mux.HandleFunc("POST /api/instances/{name}/containers/{container}/restart", handleContainerRestart())
	mux.HandleFunc("POST /api/instances/{name}/pause", handlePauseInstance(true))
	mux.HandleFunc("POST /api/instances/{name}/resume", handlePauseInstance(false))
	mux.HandleFunc("POST /api/instances/{name}/stop", handleStopInstance())
	if hub != nil {
		mux.HandleFunc("POST /api/instances/{name}/start", handleStartInstance(hub))
	} else {
		mux.HandleFunc("POST /api/instances/{name}/start", func(w http.ResponseWriter, _ *http.Request) {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
				"SSE_DISABLED",
				"start flow disabled (no event hub configured)",
				"start the server with the default config; --no-hub is a test seam")
		})
	}
}

var (
	listContainers = containers.List
	runStart       = localnet.RunStart
	runUp          = localnet.RunUp
)

type upAcceptedResponse struct {
	SchemaVersion int    `json:"schema_version"`
	Instance      string `json:"instance"`
	EventsURL     string `json:"events_url"`
}

const downTimeout = 3 * time.Minute

func firstLine(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			return s[:i]
		}
	}
	return s
}

func firstNonWarningLine(s string) string {
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == '\n' {
			line := s[start:i]
			if len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			if !looksLikeWarningLine(line) && line != "" {
				return line
			}
			start = i + 1
		}
	}
	return firstLine(s)
}

func looksLikeWarningLine(line string) bool {
	for len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
		line = line[1:]
	}
	switch {
	case len(line) >= 8 && (line[:8] == "Warning:" || line[:8] == "warning:" || line[:8] == "WARNING:"):
		return true
	case len(line) >= 5 && (line[:5] == "WARN:" || line[:5] == "warn:" || line[:5] == "Warn:"):
		return true
	}
	return false
}
