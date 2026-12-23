package harness

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
)

var listenURL = regexp.MustCompile(`http://127\.0\.0\.1:\d+`)

type Web struct {
	h      *Harness
	base   string
	client *http.Client
}

type Response struct {
	*Call
	Status int
	Body   []byte
}

func (h *Harness) StartWeb() *Web {
	h.Helper()
	args := []string{"localnet", "ui", "--port", "0"}
	item, err := h.surface.Command(args)
	h.Must(err)
	log, err := os.Create(h.OutputPath("ui.log"))
	h.Must(err)
	cmd := exec.Command(h.bin, args...)
	cmd.Env, cmd.Stderr = h.env, log
	stdout, err := cmd.StdoutPipe()
	h.Must(err)
	h.Must(cmd.Start())
	h.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		if err := cmd.Wait(); err != nil {
			h.Errorf("localnet ui did not stop cleanly: %v", err)
		}
		_ = log.Close()
	})

	found := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if url := listenURL.FindString(scanner.Text()); url != "" {
				found <- url
				break
			}
		}
		_, _ = io.Copy(io.Discard, stdout)
	}()
	w := &Web{h: h, client: &http.Client{Timeout: commandTimeout}}
	select {
	case w.base = <-found:
	case <-time.After(30 * time.Second):
		h.Fatal("localnet ui printed no URL within 30s")
	}
	call := h.record(item)
	w.Get("/healthz").Verified("answers 200")
	call.Verified("serves the printed URL")
	return w
}

func (w *Web) Get(path string) *Response {
	w.h.Helper()
	return w.expect(w.Do(http.MethodGet, path, "", nil), http.MethodGet, path)
}

func (w *Web) Post(path string, body any) *Response {
	w.h.Helper()
	data, err := json.Marshal(body)
	w.h.Must(err)
	return w.expect(w.Do(http.MethodPost, path, "application/json", bytes.NewReader(data)), http.MethodPost, path)
}

func (w *Web) Delete(path string) *Response {
	w.h.Helper()
	return w.expect(w.Do(http.MethodDelete, path, "", nil), http.MethodDelete, path)
}

func (w *Web) expect(r *Response, method, path string) *Response {
	w.h.Helper()
	if r.Status/100 != 2 {
		w.h.Fatalf("%s %s: HTTP %d\n%s", method, path, r.Status, r.Body)
	}
	return r
}

func (w *Web) Do(method, path, contentType string, body io.Reader) *Response {
	w.h.Helper()
	req, item := w.request(context.Background(), method, path, body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := w.client.Do(req)
	w.h.Must(err)
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	w.h.Must(err)
	return &Response{Call: w.h.record(item), Status: resp.StatusCode, Body: data}
}

func (w *Web) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, string) {
	w.h.Helper()
	req, err := http.NewRequestWithContext(ctx, method, w.base+path, body)
	w.h.Must(err)
	req.Header.Set("Origin", w.base)
	item, err := w.h.surface.Route(req)
	w.h.Must(err)
	return req, item
}

func (r *Response) Decode(h *Harness, into any) {
	h.Helper()
	if err := json.Unmarshal(r.Body, into); err != nil {
		h.Fatalf("decode response: %v\n%s", err, r.Body)
	}
}

type progressEvent struct {
	Kind    string `json:"kind"`
	Step    string `json:"step"`
	Summary string `json:"summary"`
	Cause   string `json:"cause"`
}

func (w *Web) WaitDone(path string) *Call {
	w.h.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	req, item := w.request(ctx, http.MethodGet, path, nil)
	resp, err := w.client.Do(req)
	w.h.Must(err)
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		w.h.Fatalf("GET %s: HTTP %d", path, resp.StatusCode)
	}
	if err := waitDone(resp.Body); err != nil {
		w.h.Fatalf("GET %s: %v", path, err)
	}
	return w.h.record(item)
}

func waitDone(stream io.Reader) error {
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(nil, 4<<20)
	last := progressEvent{}
	for scanner.Scan() {
		data, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok || strings.TrimSpace(data) == "" {
			continue
		}
		var ev progressEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return fmt.Errorf("decode progress event %q: %w", data, err)
		}
		switch ev.Kind {
		case "done":
			return nil
		case "step.failed", "cancelled":
			return fmt.Errorf("%s in step %q: %s: %s", ev.Kind, ev.Step, ev.Summary, ev.Cause)
		}
		last = ev
	}
	return fmt.Errorf("stream ended before done (last event %+v): %v", last, scanner.Err())
}
