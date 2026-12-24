package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
)

func TestStart_HoldsTheInstanceFromTheListingToTheStart(t *testing.T) {
	isolateWithoutDocker(t)
	seedInstance(t, "demo", capturedVersion, map[string]int{}, registry.StatusStopped)
	var restoreErr error
	reused := false
	var out, errw bytes.Buffer
	code := RunStart(context.Background(), progress.NopProgress{}, &out, &errw, &StartOptions{
		Name:     "demo",
		SkipWait: true,
		listContainers: func(context.Context, string) ([]containers.Info, error) {
			restoreErr = RestoreState("demo", restoredAs("demo", "ci-main"))
			return []containers.Info{{Service: "canton", State: "exited"}}, nil
		},
		NewRunner: fakeStarter(starterFn{start: func(context.Context) error { reused = true; return nil }}),
		runUp:     func(context.Context, progress.Progress, *UpOptions) int { return exitcode.ExitSuccess },
	})
	if code != exitcode.ExitSuccess || !reused || restoreErr == nil || !strings.Contains(restoreErr.Error(), "busy") {
		t.Errorf("start = %d, reused the containers %v while a restore ended with %v; %s", code, reused, restoreErr, errw.String())
	}
}

func startOverHTTP(t *testing.T, srv *httptest.Server, name, action string) (int, httpjson.ErrorBody) {
	t.Helper()
	resp, err := http.Post(srv.URL+"/api/instances/"+name+"/"+action, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var refusal httpjson.ErrorBody
	if err := json.NewDecoder(resp.Body).Decode(&refusal); err != nil {
		t.Fatalf("%s: status %d: %v", action, resp.StatusCode, err)
	}
	return resp.StatusCode, refusal
}

func TestStart_SaysBusyWhileAnotherCommandLoadsTheDatabase(t *testing.T) {
	isolateWithoutDocker(t)
	seedInstance(t, "ci-2", capturedVersion, map[string]int{}, registry.StatusStopped)
	srv, _ := resumeMux(t)
	during := func() {
		if s := readState(t, "ci-2"); !s.RestorePending {
			t.Error("the load is not running")
		}
		var out, errw bytes.Buffer
		code := RunStart(context.Background(), progress.NopProgress{}, &out, &errw, &StartOptions{Name: "ci-2"})
		if code != exitcode.ExitUserError || !strings.HasPrefix(errw.String(), `instance "ci-2" is busy`) {
			t.Errorf("start = %d: %q", code, errw.String())
		}
		for _, action := range []string{"start", "up", "recreate"} {
			if status, refusal := startOverHTTP(t, srv, "ci-2", action); status != http.StatusConflict || refusal.Code != ErrCodeInstanceBusy {
				t.Errorf("%s = %d %+v, want 409 %s", action, status, refusal, ErrCodeInstanceBusy)
			}
		}
		for _, opts := range []applyOptions{{}, {ApplyRestart: true, Input: labInput(labConfig)}} {
			if err := RefuseApply("ci-2", opts); progress.CodeOf(err) != ErrCodeInstanceBusy {
				t.Errorf("config apply is refused with %v, want %s", err, ErrCodeInstanceBusy)
			}
		}
	}
	if err := RestoreState("ci-2", func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
		state, config, err := restoredAs("ci-2", "ci-main")(startLoad)
		during()
		return state, config, err
	}); err != nil {
		t.Fatal(err)
	}
	waitJobsDrain(t, 5*time.Second)
}

func TestStart_OverHTTPSaysBusyForAnyInstanceInUse(t *testing.T) {
	isolateWithoutDocker(t)
	seedInstance(t, "demo", capturedVersion, map[string]int{}, registry.StatusStopped)
	srv, _ := resumeMux(t)
	release, err := registry.Lock("demo")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if status, refusal := startOverHTTP(t, srv, "demo", "start"); status != http.StatusConflict || refusal.Code != ErrCodeInstanceBusy {
		t.Errorf("start = %d %+v, want 409 %s", status, refusal, ErrCodeInstanceBusy)
	}
	if JobActive("demo") {
		t.Error("the refused start left a job behind")
	}
}
