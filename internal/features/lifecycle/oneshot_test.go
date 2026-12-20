package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type fakeOneShotDetector struct {
	services []string
	err      error
}

func (f fakeOneShotDetector) DetectOneShotServices(context.Context) ([]string, error) {
	return f.services, f.err
}

func TestOneShotServicesForMergesKnownAndRecorded(t *testing.T) {
	s := &registry.State{OneShotServices: []string{"splice-init", "console"}}
	got := oneShotServicesFor(s)
	want := []string{"console", "multi-sync-ready", "multi-sync-startup", "splice-init"}
	if !slices.Equal(got, want) {
		t.Errorf("oneShotServicesFor = %v, want %v", got, want)
	}
	if got := oneShotServicesFor(&registry.State{}); !slices.Equal(got, knownOneShotServices) {
		t.Errorf("oneShotServicesFor(empty) = %v, want %v", got, knownOneShotServices)
	}
}

func TestDetectOneShotServicesMergesComposeConfig(t *testing.T) {
	var out, errBuf bytes.Buffer
	got := detectOneShotServices(context.Background(),
		fakeOneShotDetector{services: []string{"bootstrap", "multi-sync-startup"}},
		&registry.State{}, &progress.TextProgress{OutW: &out, ErrW: &errBuf})
	want := []string{"bootstrap", "console", "multi-sync-ready", "multi-sync-startup"}
	if !slices.Equal(got, want) {
		t.Errorf("detectOneShotServices = %v, want %v", got, want)
	}
	if out.Len()+errBuf.Len() != 0 {
		t.Errorf("unexpected progress output: %q", out.String()+errBuf.String())
	}
}

func TestDetectOneShotServicesFallsBackToKnownListOnError(t *testing.T) {
	var out, errBuf bytes.Buffer
	got := detectOneShotServices(context.Background(),
		fakeOneShotDetector{err: errors.New("compose config failed")},
		&registry.State{OneShotServices: []string{"splice-init"}}, &progress.TextProgress{OutW: &out, ErrW: &errBuf})
	want := []string{"console", "multi-sync-ready", "multi-sync-startup", "splice-init"}
	if !slices.Equal(got, want) {
		t.Errorf("detectOneShotServices = %v, want %v", got, want)
	}
	if !strings.Contains(out.String()+errBuf.String(), "compose config failed") {
		t.Errorf("fallback was not reported: %q", out.String()+errBuf.String())
	}
}

func TestServiceState(t *testing.T) {
	cases := []struct {
		state, health string
		exitCode      int
		oneShot       bool
		want          string
	}{
		{"exited", "", 0, true, stateCompleted},
		{"exited", "", 1, true, collapseState("exited", "")},
		{"exited", "", 0, false, collapseState("exited", "")},
		{"running", "healthy", 0, true, collapseState("running", "healthy")},
		{"running", "starting", 0, false, collapseState("running", "starting")},
	}
	for _, c := range cases {
		if got := serviceState(c.state, c.health, c.exitCode, c.oneShot); got != c.want {
			t.Errorf("serviceState(%q, %q, %d, %v) = %q, want %q", c.state, c.health, c.exitCode, c.oneShot, got, c.want)
		}
	}
}

func TestStateGlyphShowsCompletedOneShots(t *testing.T) {
	if got := stateGlyph(stateCompleted); !strings.Contains(got, "completed") {
		t.Errorf("stateGlyph(%q) = %q, want it to say completed", stateCompleted, got)
	}
}

func TestRunUp_RecordsOneShotServices(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	name := "oneshot-rec"
	code, output := runUpWithStub(t, name, &composeRunnerStub{})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d, want ExitSuccess\n%s", code, output)
	}
	s, err := registry.Read(name)
	if err != nil {
		t.Fatalf("registry.Read: %v", err)
	}
	if !slices.Equal(s.OneShotServices, knownOneShotServices) {
		t.Errorf("OneShotServices = %v, want %v", s.OneShotServices, knownOneShotServices)
	}
}
