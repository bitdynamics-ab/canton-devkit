package lifecycle

import (
	"context"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

type jobRegistry struct {
	mu   sync.Mutex
	jobs map[string]context.CancelFunc
}

func newJobRegistry() *jobRegistry {
	return &jobRegistry{jobs: make(map[string]context.CancelFunc)}
}

func (r *jobRegistry) Register(name string, cancel context.CancelFunc) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.jobs[name]; exists {
		return false
	}
	r.jobs[name] = cancel
	return true
}

func (r *jobRegistry) Unregister(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.jobs, name)
}

func (r *jobRegistry) Cancel(name string) bool {
	r.mu.Lock()
	cancel, ok := r.jobs[name]
	r.mu.Unlock()
	if !ok {
		return false
	}
	cancel()
	return true
}

func (r *jobRegistry) Active(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.jobs[name]
	return ok
}

var jobs = newJobRegistry()

func JobActive(name string) bool { return jobs.Active(name) }

func StartJob(w http.ResponseWriter, hub *stream.Hub, name string, op types.Operation, label string, timeout time.Duration, run func(context.Context, progress.Progress) int) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	if !jobs.Register(name, cancel) {
		cancel()
		writeJobActive(w, name)
		return
	}

	topic := progress.TopicFor(name)
	hub.EnableBuffering(topic, progress.BufferCap)
	go func() {
		defer cancel()
		defer jobs.Unregister(name)
		defer hub.EndBuffer(topic, progress.EndedBufferTTL)
		exitCode := run(ctx, progress.NewSSEProgress(hub, name, op))
		log.Printf("%s instance %q: exit_code=%d", label, name, exitCode)
	}()

	httpjson.WriteJSON(w, http.StatusAccepted, types.CreateInstanceAccepted{
		SchemaVersion: types.SchemaVersion,
		Instance:      name,
		EventsURL:     "/api/instances/" + name + "/events",
	})
}

func writeJobActive(w http.ResponseWriter, name string) {
	httpjson.WriteErrorWithCode(w, http.StatusConflict,
		"INSTANCE_CREATING",
		"instance "+name+" has another operation running",
		"open /api/instances/"+name+"/events to watch the existing run")
}

func writeInstanceBusy(w http.ResponseWriter, name string) {
	httpjson.WriteErrorWithCode(w, http.StatusConflict,
		ErrCodeInstanceBusy,
		"instance "+name+" is busy — another op holds the lock",
		"retry once the in-flight operation finishes")
}

func beingCreated(name string) bool {
	s, err := registry.Read(name)
	return errors.Is(err, registry.ErrNotFound) || err == nil && s.Status == registry.StatusCreating
}

func jobsReset() {
	jobs = newJobRegistry()
}
