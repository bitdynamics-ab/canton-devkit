package idempotency

import (
	"bytes"
	"net/http"
	"sync"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
)

const idempotencyTTL = 10 * time.Minute

type idemEntry struct {
	done    bool
	status  int
	ctype   string
	body    []byte
	created time.Time
}

type Store struct {
	mu      sync.Mutex
	entries map[string]*idemEntry
	now     func() time.Time
}

func NewStore() *Store {
	return &Store{entries: make(map[string]*idemEntry), now: time.Now}
}

func (s *Store) Wrap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		if key == "" {
			next(w, r)
			return
		}
		ck := r.Method + " " + r.URL.Path + " " + key

		s.mu.Lock()
		s.gcLocked()
		if e, ok := s.entries[ck]; ok {
			if e.done {
				s.mu.Unlock()
				s.replay(w, e)
				return
			}
			s.mu.Unlock()
			httpjson.WriteErrorWithCode(w, http.StatusConflict, "IDEMPOTENCY_IN_FLIGHT",
				"a request with this Idempotency-Key is already in flight")
			return
		}
		e := &idemEntry{created: s.now()}
		s.entries[ck] = e
		s.mu.Unlock()

		rec := &captureWriter{ResponseWriter: w, status: http.StatusOK}
		next(rec, r)

		s.mu.Lock()
		if rec.status >= 500 {
			delete(s.entries, ck)
			s.mu.Unlock()
			return
		}
		e.done = true
		e.status = rec.status
		e.ctype = w.Header().Get("Content-Type")
		e.body = rec.buf.Bytes()
		s.mu.Unlock()
	}
}

func (s *Store) replay(w http.ResponseWriter, e *idemEntry) {
	if e.ctype != "" {
		w.Header().Set("Content-Type", e.ctype)
	}
	w.Header().Set("Idempotency-Replayed", "true")
	w.WriteHeader(e.status)
	_, _ = w.Write(e.body)
}

func (s *Store) gcLocked() {
	cutoff := s.now().Add(-idempotencyTTL)
	for k, e := range s.entries {
		if e.created.Before(cutoff) {
			delete(s.entries, k)
		}
	}
}

type captureWriter struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (c *captureWriter) WriteHeader(code int) {
	c.status = code
	c.ResponseWriter.WriteHeader(code)
}

func (c *captureWriter) Write(b []byte) (int, error) {
	c.buf.Write(b)
	return c.ResponseWriter.Write(b)
}
