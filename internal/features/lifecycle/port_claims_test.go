package lifecycle

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/uiports"
)

func requirePortsOf(t *testing.T, code int, rec *upRecorder, owner string, says ...string) {
	t.Helper()
	if code != exitcode.ExitPreflightFail || rec.failed != progress.StepPreflight || rec.code != ErrCodePortsInUse {
		t.Fatalf("up = %d at %s (%s): %s: %s", code, rec.failed, rec.code, rec.summary, rec.cause)
	}
	for _, want := range append(says, "belong to instance "+owner+", which keeps them while it is stopped", "or remove "+owner) {
		if !strings.Contains(rec.cause, want) {
			t.Errorf("refusal %q lacks %q", rec.cause, want)
		}
	}
}

func TestRunUp_RefusesTheFixedPortsOfAStoppedInstance(t *testing.T) {
	u := newConfigUp(t)
	base := freeBase(t, 200)
	fixed := fmt.Sprintf("basePort: %d\n%s", base, labConfig)
	u.mustUp("lab", fixed)
	markStopped(t, "lab")

	for try := range 2 {
		code, rec := u.up("other", fixed)
		requirePortsOf(t, code, rec, "lab",
			fmt.Sprintf("APP_USER_UI_PORT=%d, ", base), "alpha ledger=", "pick a different basePort, ", "`localnet up other --file /lab/localnet.yaml`")
		if u.stub.upCalls != 0 {
			t.Errorf("try %d: compose ran with the ports of another instance", try)
		}
		requireNoRecord(t, "other")
	}
	flag := &upRecorder{}
	code := u.run(flag, &UpOptions{Name: "plain", Version: configTag, PortBase: base + 1})
	requirePortsOf(t, code, flag, "lab", fmt.Sprintf("APP_USER_UI_PORT=%d, ", base+1), "pick a different --port-base, ")

	if code, rec := u.up("lab", fixed); code != exitcode.ExitSuccess {
		t.Errorf("the instance itself = %d at %s: %s", code, rec.failed, rec.cause)
	}
}

func TestRunUp_RefusesTheFixedPortsOfAnInstanceThatIsStarting(t *testing.T) {
	u := newConfigUp(t)
	free := freeBase(t, 200)
	for try, base := range []int{free, free + 100} {
		fixed, err := DeriveUIPorts(uiports.EnvVars(), base)
		if err != nil {
			t.Fatal(err)
		}
		waited := false
		u.onWait = func() {
			waited = true
			s := readState(t, "one")
			if s.Status != registry.StatusCreating {
				t.Errorf("up %d: status %s", try, s.Status)
			}
			for ev, port := range fixed {
				if got := s.Ports[UIPortEnvVarToStateKey[ev]]; got != port {
					t.Errorf("up %d: recorded %s=%d, want %d", try, ev, got, port)
				}
			}
			second, rec := &configUp{t: t, projectDir: u.projectDir}, &upRecorder{}
			code := second.run(rec, &UpOptions{Name: "two", Version: configTag, PortBase: base})
			requirePortsOf(t, code, rec, "one", fmt.Sprintf("APP_USER_UI_PORT=%d, ", base))
		}
		rec := &upRecorder{}
		if code := u.run(rec, &UpOptions{Name: "one", Version: configTag, PortBase: base}); code != exitcode.ExitSuccess {
			t.Fatalf("up %d = %d at %s: %s", try, code, rec.failed, rec.cause)
		}
		if !waited {
			t.Fatalf("up %d waited for nothing", try)
		}
		markStopped(t, "one")
	}
}

func TestRunUp_RecreateKeepsThePortsOfTheInstanceWhileItRemovesIt(t *testing.T) {
	u := newConfigUp(t)
	before := u.mustUp("lab", labConfig).Ports
	calls := recordProjectCalls(t)
	calls.during = func() error {
		if ports := readState(t, "lab").Ports; !maps.Equal(ports, before) {
			t.Errorf("recorded ports %v, want %v", ports, before)
		}
		return nil
	}
	u.mustRun(&UpOptions{Name: "lab", Recreate: true, Config: labInput(labConfig)})
	if len(calls.removed) != 1 {
		t.Errorf("removed %v", calls.removed)
	}
}

func TestRunUp_ACopyKeepsTheFixedPortsOfItsSnapshot(t *testing.T) {
	u := newConfigUp(t)
	base := freeBase(t, 200)
	u.mustUp("lab", fmt.Sprintf("basePort: %d\n%s", base, labConfig))
	src := u.snapshotOf("lab")
	markStopped(t, "lab")
	u.mustUp("copy", labConfig)
	markStopped(t, "copy")

	restoreInto(t, "copy", src)
	for _, after := range []string{"the restore", "another stop"} {
		u.mustRun(&UpOptions{Name: "copy"})
		if port := readState(t, "copy").Ports["app_user_ui"]; port != base {
			t.Errorf("app_user_ui after %s = %d, want %d", after, port, base)
		}
		markStopped(t, "copy")
	}
}
