package localnet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

func TestRunUp_AFailedVerifyKeepsTheInstanceRunning(t *testing.T) {
	u := newTopologyUp(t)
	u.prov.node("beta").forget = true
	code, rec := u.up("prov", provisionedLab)
	if code != ExitCheckFailed || rec.failed != StepVerify {
		t.Fatalf("RunUp = %d at %s, want exit 5 at verify", code, rec.failed)
	}
	if rec.summary != "1 declared check is not met" {
		t.Errorf("summary %q", rec.summary)
	}
	for _, want := range []string{"declared.user.beta.issuer-app", "canton-devkit localnet topology verify prov"} {
		if !strings.Contains(rec.cause, want) {
			t.Errorf("cause %q lacks %q", rec.cause, want)
		}
	}
	state, _ := registry.Read("prov")
	if state.Status != registry.StatusRunning {
		t.Errorf("status %s, want running", state.Status)
	}
	last, err := LastVerifyReport("prov")
	if err != nil || last == nil || last.Overall != types.CheckUnhealthy {
		t.Fatalf("saved report %+v, %v", last, err)
	}

	u.prov.node("beta").forget = false
	var out, errw bytes.Buffer
	if code := RunTopologyVerify(context.Background(), &out, &errw, TopologyVerifyOptions{Name: "prov", Format: "json"}); code != ExitSuccess {
		t.Fatalf("verify after the fix = %d: %s%s", code, out.String(), errw.String())
	}
	var report types.CheckReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Results[0].ID != "registry.state" || report.Overall != types.CheckHealthy {
		t.Fatalf("report %+v", report)
	}
	for _, r := range report.Results[1:] {
		if !strings.HasPrefix(r.ID, "declared.") {
			t.Errorf("topology verify ran %s", r.ID)
		}
	}
	st, err := TopologyStatus("prov")
	if err != nil || st.LastVerify == nil || st.LastVerify.Overall != types.CheckHealthy || st.Source != "/lab/localnet.yaml" || len(st.Plan.Users) != 1 {
		t.Fatalf("status %+v, %v", st, err)
	}
}

func TestRunUp_SkipVerify(t *testing.T) {
	u := newTopologyUp(t)
	u.prov.node("beta").forget = true
	rec := &upRecorder{}
	code := u.run(rec, &UpOptions{Name: "skip", SkipVerify: true, Topology: &TopologyInput{YAML: []byte(provisionedLab)}})
	if code != ExitSuccess || slices.Contains(rec.started, StepVerify) {
		t.Fatalf("RunUp = %d, steps %v", code, rec.started)
	}
	if !UpOptionsFromRequest(types.CreateInstanceRequest{Name: "x", SkipVerify: true}).SkipVerify {
		t.Fatal("skip_verify dropped")
	}
}

func TestRunTopologyVerify_StoppedAndMissingInstances(t *testing.T) {
	u := newTopologyUp(t)
	state := u.mustUp("prov", provisionedLab)
	state.Status = registry.StatusStopped
	if err := registry.Write(state); err != nil {
		t.Fatal(err)
	}
	var out, errw bytes.Buffer
	if code := RunTopologyVerify(context.Background(), &out, &errw, TopologyVerifyOptions{Name: "prov", Format: "table"}); code != ExitCheckFailed {
		t.Fatalf("stopped = %d", code)
	}
	if !strings.Contains(out.String(), "the instance is stopped") || !strings.Contains(out.String(), "skipped because registry.state did not pass") {
		t.Errorf("stopped output:\n%s", out.String())
	}

	for name, want := range map[string]string{
		"ghost": `instance "ghost" not registered`,
		"":      "",
	} {
		errw.Reset()
		code := RunTopologyVerify(context.Background(), &out, &errw, TopologyVerifyOptions{Name: name})
		if name == "" {
			if code != ExitCheckFailed {
				t.Errorf("default instance = %d: %s", code, errw.String())
			}
			continue
		}
		if code != ExitUserError || !strings.Contains(errw.String(), want) {
			t.Errorf("%s = %d: %s", name, code, errw.String())
		}
	}
	if _, err := TopologyStatus("ghost"); !errors.Is(err, registry.ErrNotFound) {
		t.Errorf("status of a missing instance: %v", err)
	}
}

func TestRunTopologyVerify_NeedsATopology(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if err := registry.Write(&registry.State{Name: "plain", Status: registry.StatusRunning, DataDir: registry.DataDirFor("plain")}); err != nil {
		t.Fatal(err)
	}
	var out, errw bytes.Buffer
	if code := RunTopologyVerify(context.Background(), &out, &errw, TopologyVerifyOptions{Name: "plain"}); code != ExitUserError || !strings.Contains(errw.String(), "localnet up plain -f <file>") {
		t.Fatalf("plain = %d: %s", code, errw.String())
	}
	if _, err := TopologyStatus("plain"); !errors.Is(err, ErrNoTopology) {
		t.Fatalf("status: %v", err)
	}
}

func TestLastVerifyReport(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if r, err := LastVerifyReport("lab"); r != nil || err != nil {
		t.Fatalf("no report yet = %v, %v", r, err)
	}
	dir := topologyDir("lab")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeVerifyReport(dir, types.CheckReport{Overall: types.CheckDegraded}); err != nil {
		t.Fatal(err)
	}
	if r, err := LastVerifyReport("lab"); err != nil || r.Overall != types.CheckDegraded {
		t.Fatalf("report = %+v, %v", r, err)
	}
	if err := os.WriteFile(filepath.Join(dir, TopologyVerifyFile), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LastVerifyReport("lab"); err == nil || !strings.Contains(err.Error(), TopologyVerifyFile) {
		t.Fatalf("corrupt report: %v", err)
	}
}

func TestTopologyStatus_ReportsWhetherEachDARIsBuiltNow(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	if err := registry.Write(&registry.State{Name: "lab", Status: registry.StatusRunning, DataDir: registry.DataDirFor("lab"), Topology: &registry.Topology{Digest: "d", Source: "/lab/localnet.yaml"}}); err != nil {
		t.Fatal(err)
	}
	built := filepath.Join(t.TempDir(), "assets-1.0.0.dar")
	if err := os.WriteFile(built, []byte("dar"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan := types.TopologyPlan{SpliceVersion: "0.10.4", Packages: []types.TopologyPackagePlan{{Name: "assets", DARs: []types.TopologyDAR{
		{Name: "assets", Path: built},
		{Name: "gone", Path: filepath.Join(t.TempDir(), "gone.dar"), Exists: true},
	}}}}
	data, _ := json.Marshal(savedPlan{SchemaVersion: savedPlanSchema, Plan: &plan})
	if err := os.MkdirAll(topologyDir("lab"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(topologyDir("lab"), TopologyPlanFile), data, 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := TopologyStatus("")
	if err != nil {
		t.Fatal(err)
	}
	dars := st.Plan.Packages[0].DARs
	if st.Instance != "lab" || !dars[0].Exists || dars[1].Exists || st.LastVerify != nil {
		t.Fatalf("status %+v, dars %+v", st, dars)
	}
}
