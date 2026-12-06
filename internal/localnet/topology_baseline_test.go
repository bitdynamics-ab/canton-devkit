package localnet

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
)

func TestTopologyPlanReport_ComparesWithTheBaselineUpSaved(t *testing.T) {
	u := newTopologyUp(t)
	u.mustUp("lab", labTopology)
	saved := savedPlanFor(t, "lab")

	same := TopologyPlanReport([]byte(labTopology), "lab", nil, topology.DamlProject{})
	if !same.Valid || same.Changes == nil || same.Changes.Basis != topology.BasisSaved || same.Changes.Class != topology.ChangeNone || len(same.Changes.Items) != 0 {
		t.Fatalf("plan of the file up applied: %+v", same.Changes)
	}
	if same.Plan.Digest != saved.Digest {
		t.Fatalf("plan digest %s, saved %s: the preview and up disagree", same.Plan.Digest, saved.Digest)
	}
	for _, n := range saved.Nodes {
		if got := nodeNamed(same.Plan, n.Name); got.Slot != n.Slot || got.Ports != n.Ports {
			t.Errorf("%s: planned slot %d ports %+v, saved slot %d ports %+v", n.Name, got.Slot, got.Ports, n.Slot, n.Ports)
		}
	}

	unpinned := strings.Replace(labTopology, "spliceVersion: 0.10.2\n", "", 1)
	if r := TopologyPlanReport([]byte(unpinned), "lab", nil, topology.DamlProject{}); !r.Valid || r.Plan.SpliceVersion != "0.10.2" || r.Changes.Class != topology.ChangeNone {
		t.Fatalf("a file without spliceVersion must plan with the instance's version, as up does: %+v %+v", r.Issues, r.Changes)
	}

	grown := TopologyPlanReport([]byte(labTopology+"    parties: [{hint: bob}]\n"), "lab", nil, topology.DamlProject{})
	if grown.Changes.Basis != topology.BasisSaved || grown.Changes.Class != topology.ChangeProvision {
		t.Fatalf("grown: %+v", grown.Changes)
	}
}

func TestRunUp_RefusesWhenTheSavedPlanIsLost(t *testing.T) {
	u := newTopologyUp(t)
	u.mustUp("lab", labTopology)
	if err := os.Remove(filepath.Join(TopologyDir("lab"), TopologyPlanFile)); err != nil {
		t.Fatal(err)
	}
	for _, yaml := range []string{labTopology, labTopology + "  - name: gamma\n"} {
		code, rec := u.up("lab", yaml)
		if code != ExitUserError || rec.failed != StepPlan || !strings.Contains(rec.cause, "saved topology plan is missing") || !strings.Contains(rec.cause, "localnet remove lab") {
			t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.cause)
		}
	}
	if u.stub.upCalls != 0 {
		t.Error("compose ran without a baseline")
	}
	r := TopologyPlanReport([]byte(labTopology), "lab", nil, topology.DamlProject{})
	if r.Changes != nil || len(r.Issues) == 0 || !strings.Contains(r.Issues[len(r.Issues)-1].Message, "saved topology plan is missing") {
		t.Fatalf("plan with a lost baseline: %+v", r.Issues)
	}
	if _, err := TopologyStatus("lab"); !errors.Is(err, ErrLostBaseline) {
		t.Fatalf("status error %v", err)
	}
}

func TestRunUp_AnInterruptedFirstUpHasNoBaselineToKeep(t *testing.T) {
	u := newTopologyUp(t)
	u.mustUp("lab", labTopology)
	s, _ := registry.Read("lab")
	s.Topology.Applied = ""
	s.Status = registry.StatusFailed
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(TopologyDir("lab"), TopologyPlanFile)); err != nil {
		t.Fatal(err)
	}
	u.mustUp("lab", labTopology+"  - name: gamma\n")
	after, _ := registry.Read("lab")
	if after.Topology.Applied != savedPlanFor(t, "lab").Digest {
		t.Fatalf("applied %q, saved %q", after.Topology.Applied, savedPlanFor(t, "lab").Digest)
	}
}

func TestRunUp_FailsWhenThePlanCannotBeSaved(t *testing.T) {
	u := newTopologyUp(t)
	u.prov.node("beta").seen = func() {
		if err := os.MkdirAll(filepath.Join(TopologyDir("prov"), TopologyPlanFile+".tmp", "blocker"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	code, rec := u.up("prov", provisionedLab)
	if code != ExitRuntimeFailure || rec.failed != StepProvision || rec.summary != "Could not save the topology plan" {
		t.Fatalf("RunUp = %d at %s: %s", code, rec.failed, rec.summary)
	}
	s, _ := registry.Read("prov")
	if s.Status != registry.StatusFailed || s.Topology.Applied != "" {
		t.Fatalf("status %s applied %q", s.Status, s.Topology.Applied)
	}
	if plan, err := readSavedPlan("prov"); plan != nil || err != nil {
		t.Fatalf("saved plan %v, %v", plan, err)
	}
}

func TestRunUp_RefusesARemoteTopology(t *testing.T) {
	u := newTopologyUp(t)
	remote := "version: 1\nremote: {host: example.invalid, user: ops}\nspliceVersion: 0.10.2\nvalidators: [{name: alpha}]\n"
	code, rec := u.up("far", remote)
	if code != ExitUserError || rec.failed != StepLoadTopology {
		t.Fatalf("RunUp = %d at %s", code, rec.failed)
	}
	for _, want := range []string{"on this machine only, not on example.invalid", "docs/remote-vps-walkthrough.md"} {
		if !strings.Contains(rec.cause, want) {
			t.Errorf("cause %q lacks %q", rec.cause, want)
		}
	}
	if u.stub != nil && u.stub.upCalls != 0 {
		t.Error("compose ran for a remote topology")
	}
	if _, err := registry.Read("far"); !errors.Is(err, registry.ErrNotFound) {
		t.Errorf("a refused remote topology was registered: %v", err)
	}
}

func TestTopologyName(t *testing.T) {
	for yaml, want := range map[string]string{
		"version: 1\nname: m1review\n": "m1review",
		"version: 1\n":                 "",
		"version: 1\nname: Bad_Name\n": "",
		"version: [":                   "",
	} {
		if got := TopologyName([]byte(yaml)); got != want {
			t.Errorf("TopologyName(%q) = %q, want %q", yaml, got, want)
		}
	}
}
