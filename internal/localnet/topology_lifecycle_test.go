package localnet

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

func stopped(t *testing.T, name string) {
	t.Helper()
	s, err := registry.Read(name)
	if err != nil {
		t.Fatal(err)
	}
	s.Status = registry.StatusStopped
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
}

func (u *topologyUp) start(opts *StartOptions, live bool) (int, *upRecorder, string) {
	u.t.Helper()
	rec := &upRecorder{}
	opts.listContainers = func(context.Context, string) ([]containers.Info, error) {
		if !live {
			return nil, nil
		}
		return []containers.Info{{Service: "canton", State: "exited"}}, nil
	}
	opts.NewRunner = fakeStarter(starterFn{
		start: func(context.Context) error { return nil },
		wait:  func(context.Context) error { return nil },
	})
	opts.runUp = func(_ context.Context, prog Progress, o *UpOptions) int { return u.run(prog, o) }
	var out, errw bytes.Buffer
	code := RunStart(context.Background(), rec, &out, &errw, opts)
	return code, rec, out.String() + errw.String()
}

func TestRunStart_ReplaysTheTopologyWhenTheContainersWereRemoved(t *testing.T) {
	u := newTopologyUp(t)
	u.mustUp("prov", provisionedLab)
	stopped(t, "prov")

	code, rec, out := u.start(&StartOptions{Name: "prov"}, false)
	if code != ExitSuccess {
		t.Fatalf("RunStart = %d at %s: %s %s", code, rec.failed, rec.cause, out)
	}
	if rec.finished[StepLoadTopology] == "" || !slices.Contains(rec.started, StepProvision) {
		t.Fatalf("steps %v: start must replay the saved topology and provision it", rec.started)
	}
	if slices.Contains(rec.started, StepVerify) {
		t.Fatal("start verified without --verify")
	}
	state, _ := registry.Read("prov")
	if state.Status != registry.StatusRunning || state.Topology.Source != "/lab/localnet.yaml" || len(state.Topology.Participants) < 2 {
		t.Fatalf("state after the replay: %s %+v", state.Status, state.Topology)
	}

	stopped(t, "prov")
	u.prov.node("beta").forget = true
	code, rec, _ = u.start(&StartOptions{Name: "prov", Verify: true}, false)
	if code != ExitCheckFailed || rec.failed != StepVerify {
		t.Fatalf("RunStart --verify = %d at %s, want exit 5 at verify", code, rec.failed)
	}
}

func TestRunStart_VerifiesAfterAFastStartOnlyWhenAsked(t *testing.T) {
	u := newTopologyUp(t)
	u.mustUp("prov", provisionedLab)
	u.prov.node("beta").forget = true

	stopped(t, "prov")
	if code, rec, out := u.start(&StartOptions{Name: "prov"}, true); code != ExitSuccess || len(rec.started) != 0 {
		t.Fatalf("plain start = %d, steps %v: %s", code, rec.started, out)
	}

	stopped(t, "prov")
	code, rec, out := u.start(&StartOptions{Name: "prov", Verify: true}, true)
	if code != ExitCheckFailed || !strings.Contains(rec.cause, "declared.user.beta.issuer-app") {
		t.Fatalf("start --verify = %d, cause %q: %s", code, rec.cause, out)
	}

	u.prov.node("beta").forget = false
	if code, rec, out := u.start(&StartOptions{Name: "prov", Verify: true}, true); code != ExitSuccess || !strings.Contains(out, "already running") || rec.finished[StepVerify] == "" {
		t.Fatalf("start --verify on a running instance = %d: %s", code, out)
	}
}

func TestRunStart_VerifyNeedsATopologyAndTheWait(t *testing.T) {
	seedRunningInstance(t, "demo")
	stopped(t, "demo")
	noUp := func(context.Context, Progress, *UpOptions) int { t.Fatal("must not run up"); return 0 }
	for _, tc := range []struct {
		opts StartOptions
		want string
	}{
		{StartOptions{Name: "demo", Verify: true}, "was not created from a topology file"},
		{StartOptions{Name: "fresh", Verify: true}, "no topology to verify"},
		{StartOptions{Name: "demo", Verify: true, SkipWait: true}, "drop --no-wait"},
	} {
		opts := tc.opts
		opts.runUp = noUp
		var out, errw bytes.Buffer
		if code := RunStart(context.Background(), NewTextProgress(&out, &errw), &out, &errw, &opts); code != ExitUserError || !strings.Contains(errw.String(), tc.want) {
			t.Errorf("%+v: exit %d, %q", tc.opts, code, errw.String())
		}
	}
}
