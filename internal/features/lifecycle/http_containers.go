package lifecycle

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type ContainerHealth struct {
	Name     string         `json:"name"`
	Service  string         `json:"service"`
	State    string         `json:"state"`
	Health   string         `json:"health,omitempty"`
	Status   string         `json:"status"`
	Image    string         `json:"image,omitempty"`
	ExitCode int            `json:"exit_code"`
	OneShot  bool           `json:"one_shot,omitempty"`
	Verdict  docker.Verdict `json:"verdict"`
}

func annotateOneShots(health []ContainerHealth, state *registry.State) {
	oneShot := oneShotSet(state)
	for i := range health {
		health[i].OneShot = oneShot[health[i].Service]
		health[i].Verdict = docker.ClassifyContainer(health[i].State, health[i].Health, health[i].ExitCode, health[i].OneShot)
	}
}

type ContainersResponse struct {
	SchemaVersion   int               `json:"schema_version"`
	Instance        string            `json:"instance"`
	Containers      []ContainerHealth `json:"containers"`
	HealthyCount    int               `json:"healthy_count"`
	StartingCount   int               `json:"starting_count"`
	UnhealthyCount  int               `json:"unhealthy_count"`
	RestartingCount int               `json:"restarting_count"`
	ExitedCount     int               `json:"exited_count"`
	CompletedCount  int               `json:"completed_count"`

	CPUPercent    *float64 `json:"cpu_percent,omitempty"`
	MemUsedBytes  *int64   `json:"mem_used_bytes,omitempty"`
	MemLimitBytes *int64   `json:"mem_limit_bytes,omitempty"`
}

func handleInstanceContainers() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := registry.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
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

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()

		health, runErr := containersList(ctx, state.ComposeProject)
		if runErr != nil {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
				"DOCKER_PROBE_FAILED",
				"could not query docker for compose project "+state.ComposeProject,
				runErr.Error())
			return
		}

		annotateOneShots(health, state)
		resp := ContainersResponse{
			SchemaVersion: types.SchemaVersion,
			Instance:      name,
			Containers:    health,
		}
		for _, c := range health {
			if c.Verdict == docker.VerdictCompleted {
				resp.CompletedCount++
				continue
			}
			switch c.Health {
			case "healthy":
				resp.HealthyCount++
			case "starting":
				resp.StartingCount++
			case "unhealthy":
				resp.UnhealthyCount++
			}
			switch c.State {
			case "restarting":
				resp.RestartingCount++
			case "exited", "dead":
				resp.ExitedCount++
			}
		}

		if len(health) > 0 {
			names := make([]string, len(health))
			for i, c := range health {
				names[i] = c.Name
			}
			statCtx, statCancel := context.WithTimeout(r.Context(), 4*time.Second)
			if stats, err := containers.Stats(statCtx, names); err == nil {
				resp.CPUPercent, resp.MemUsedBytes, resp.MemLimitBytes = aggregateContainerStats(health, stats)
			}
			statCancel()
		}
		httpjson.WriteJSON(w, http.StatusOK, resp)
	}
}

func aggregateContainerStats(health []ContainerHealth, stats map[string]containers.Stat) (cpu *float64, used, limit *int64) {
	var cpuSum float64
	var usedSum, limitSum int64
	var any bool
	for _, c := range health {
		if s, ok := stats[c.Name]; ok {
			cpuSum += s.CPUPct
			usedSum += s.MemBytes
			limitSum += s.MemLimit
			any = true
		}
	}
	if !any {
		return nil, nil, nil
	}
	used = &usedSum
	cpu = &cpuSum
	if limitSum > 0 {
		limit = &limitSum
	}
	return cpu, used, limit
}

func containersList(ctx context.Context, project string) ([]ContainerHealth, error) {
	infos, err := containers.List(ctx, project)
	if err != nil {
		return nil, err
	}
	return containerHealth(infos), nil
}

func containerHealth(infos []containers.Info) []ContainerHealth {
	out := make([]ContainerHealth, 0, len(infos))
	for _, c := range infos {
		out = append(out, ContainerHealth{
			Name:     c.Name,
			Service:  c.Service,
			State:    c.State,
			Health:   c.Health,
			Status:   c.Status,
			Image:    c.Image,
			ExitCode: c.ExitCode,
		})
	}
	return out
}

func handleContainerLogs() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		container := r.PathValue("container")
		if err := registry.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
			return
		}
		if !validContainerName(container) {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid container name",
				"container names are alphanumeric + hyphens; arbitrary shell metachars rejected")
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

		probeCtx, cancelProbe := context.WithTimeout(r.Context(), 5*time.Second)
		belongsErr := containers.BelongsToProject(probeCtx, state.ComposeProject, container)
		cancelProbe()
		if belongsErr != nil {
			if errors.Is(belongsErr, containers.ErrContainerNotInProject) {
				httpjson.WriteErrorWithCode(w, http.StatusNotFound,
					httpjson.ErrCodeNotFound,
					"container "+container+" not in compose project "+state.ComposeProject)
				return
			}
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
				"DOCKER_PROBE_FAILED",
				"could not query docker", belongsErr.Error())
			return
		}

		tail := 200
		if t := r.URL.Query().Get("tail"); t != "" {
			if n, err := parseClampedInt(t, 10, 2000); err == nil {
				tail = n
			}
		}
		since := r.URL.Query().Get("since")
		if since != "" && !validDuration(since) {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid since duration",
				"format: <number><h|m|s>, e.g. 5m, 30s, 2h")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		body, err := containers.Logs(ctx, container, containers.LogsOptions{
			Tail:  tail,
			Since: since,
		})
		if err != nil && body == "" {
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
				"DOCKER_LOGS_FAILED",
				"could not tail container logs", err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}
}

func handleContainerRestart() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		container := r.PathValue("container")
		if err := registry.ValidateName(name); err != nil {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid instance name: "+err.Error())
			return
		}
		if !validContainerName(container) {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"invalid container name")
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

		if err := refuseContainerRestart(state); err != nil {
			writeRefusal(w, name, err)
			return
		}

		probeCtx, cancelProbe := context.WithTimeout(r.Context(), 5*time.Second)
		belongsErr := containers.BelongsToProject(probeCtx, state.ComposeProject, container)
		cancelProbe()
		if belongsErr != nil {
			if errors.Is(belongsErr, containers.ErrContainerNotInProject) {
				httpjson.WriteErrorWithCode(w, http.StatusNotFound,
					httpjson.ErrCodeNotFound,
					"container "+container+" not in compose project "+state.ComposeProject)
				return
			}
			httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
				"DOCKER_PROBE_FAILED",
				"could not query docker", belongsErr.Error())
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if err := containers.Restart(ctx, container); err != nil {
			log.Printf("restart container %q: %v", container, err)
			httpjson.WriteErrorWithCode(w, http.StatusInternalServerError,
				"CONTAINER_RESTART_FAILED",
				"failed to restart "+container+": "+firstLine(err.Error()))
			return
		}
		log.Printf("restart container %q: ok", container)
		w.WriteHeader(http.StatusNoContent)
	}
}

func validContainerName(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

func validDuration(s string) bool {
	if len(s) < 2 || len(s) > 6 {
		return false
	}
	last := s[len(s)-1]
	if last != 'h' && last != 'm' && last != 's' {
		return false
	}
	for i := 0; i < len(s)-1; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parseClampedInt(s string, lo, hi int) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, err
	}
	if n < lo {
		return lo, nil
	}
	if n > hi {
		return hi, nil
	}
	return n, nil
}
