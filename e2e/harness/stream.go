package harness

import (
	"bufio"
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
)

type Stream struct {
	*Call
	mu     sync.Mutex
	events []string
}

func (w *Web) URL() string { return w.base }

func (w *Web) Subscribe(path string) *Stream {
	w.h.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w.h.Cleanup(cancel)
	req, item := w.request(ctx, http.MethodGet, path, nil)
	resp, err := (&http.Client{}).Do(req)
	w.h.Must(err)
	if resp.StatusCode != http.StatusOK {
		w.h.Fatalf("GET %s: HTTP %d", path, resp.StatusCode)
	}
	s := &Stream{Call: w.h.record(item)}
	go func() {
		defer func() { _ = resp.Body.Close() }()
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(nil, 4<<20)
		for scanner.Scan() {
			if data, ok := strings.CutPrefix(scanner.Text(), "data:"); ok {
				s.mu.Lock()
				s.events = append(s.events, strings.TrimSpace(data))
				s.mu.Unlock()
			}
		}
	}()
	return s
}

func (s *Stream) Events() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.events)
}
