package lifecycle

import (
	"context"
	"sync"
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

func jobsReset() {
	jobs = newJobRegistry()
}
