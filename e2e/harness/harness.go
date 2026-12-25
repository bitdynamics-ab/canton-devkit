package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	envBinary  = "DEVKIT_E2E_BIN"
	envSurface = "DEVKIT_E2E_SURFACE"
	envOutput  = "DEVKIT_E2E_OUT"
	envSplice  = "DEVKIT_E2E_SPLICE_VERSION"

	commandTimeout = 25 * time.Minute
)

type Harness struct {
	testing.TB
	Version string

	journey string
	bin     string
	env     []string
	out     string
	surface *Surface
	calls   []*Call
}

func New(t testing.TB, journey string) *Harness {
	t.Helper()
	bin := os.Getenv(envBinary)
	if bin == "" {
		t.Skipf("%s is not set; see CONTRIBUTING.md, End-to-end tests", envBinary)
	}
	bin, err := filepath.Abs(bin)
	if err != nil {
		t.Fatal(err)
	}
	h := &Harness{TB: t, journey: journey, bin: bin, out: os.Getenv(envOutput)}
	if h.out == "" {
		h.out = t.TempDir()
	}
	h.Must(os.MkdirAll(h.out, 0o755))
	surface, err := LoadSurface(os.Getenv(envSurface))
	h.Must(err)
	h.surface = surface

	registry, err := os.MkdirTemp("", "devkit-e2e-")
	h.Must(err)
	t.Cleanup(func() { _ = os.RemoveAll(registry) })
	h.env = append(os.Environ(),
		"CANTON_DEVKIT_REGISTRY="+registry, "DO_NOT_TRACK=1", "NO_COLOR=1")

	t.Cleanup(func() {
		report := buildReport(h.journey, h.Version, !t.Failed(), h.calls)
		if err := report.write(h.out); err != nil {
			t.Errorf("write coverage report: %v", err)
		}
	})
	return h
}

func (h *Harness) Must(err error) {
	h.Helper()
	if err != nil {
		h.Fatal(err)
	}
}

func (h *Harness) Step(name string, run func()) {
	h.Helper()
	h.Logf("--- %s", name)
	begin := time.Now()
	run()
	h.Logf("--- %s: ok (%s)", name, time.Since(begin).Round(time.Second))
}

func (h *Harness) Eventually(timeout time.Duration, what string, check func() error) {
	h.Helper()
	deadline := time.Now().Add(timeout)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			h.Fatalf("%s: not true after %s: %v", what, timeout, err)
		}
		time.Sleep(2 * time.Second)
	}
}

func (h *Harness) OutputPath(name string) string {
	return filepath.Join(h.out, h.journey+"-"+name)
}

func (h *Harness) record(items ...string) *Call {
	c := &Call{items: items}
	h.calls = append(h.calls, c)
	return c
}

func (h *Harness) SelectVersion(versions []CatalogueVersion) {
	h.Helper()
	newest, err := NewestStable(versions)
	h.Must(err)
	h.Version = newest
	if override := os.Getenv(envSplice); override != "" {
		h.Version = override
	}
	h.Logf("Splice version %s", h.Version)
}

type Result struct {
	*Call
	Stdout   string
	Stderr   string
	ExitCode int
}

func (h *Harness) CLI(args ...string) *Result {
	h.Helper()
	r := h.TryCLI(args...)
	if r.ExitCode != 0 {
		h.Fatalf("canton-devkit %s: exit %d\nstdout:\n%s\nstderr:\n%s",
			strings.Join(args, " "), r.ExitCode, r.Stdout, r.Stderr)
	}
	return r
}

func (h *Harness) TryCLI(args ...string) *Result {
	h.Helper()
	return h.tryCLI(h.env, args...)
}

func (h *Harness) TryCLIWithoutDocker(args ...string) *Result {
	h.Helper()
	return h.tryCLI(append(slices.Clone(h.env), "PATH="+h.TempDir()), args...)
}

func (h *Harness) tryCLI(env []string, args ...string) *Result {
	h.Helper()
	item, err := h.surface.Command(args)
	h.Must(err)
	r := h.run(h.bin, "", env, args)
	r.Call = h.record(item)
	return r
}

func (h *Harness) run(bin, dir string, env, args []string) *Result {
	h.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, &stdout, &stderr
	err := cmd.Run()
	r := &Result{Stdout: stdout.String(), Stderr: stderr.String()}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		r.ExitCode = exit.ExitCode()
	case err != nil:
		h.Fatalf("%s %s: %v", bin, strings.Join(args, " "), err)
	}
	return r
}

func (r *Result) Decode(h *Harness, into any) {
	h.Helper()
	body := r.Stdout
	if i := strings.LastIndex("\n"+body, "\n{\n"); i > 0 {
		body = body[i:]
	}
	if err := json.Unmarshal([]byte(body), into); err != nil {
		h.Fatalf("decode output: %v\n%s", err, r.Stdout)
	}
}
