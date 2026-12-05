package localnet

import (
	"bytes"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
)

func TestPrintTopologyPlanSeparatesChangesThatNeedNoAction(t *testing.T) {
	plan := &types.TopologyPlan{Instance: "lab", SpliceVersion: "0.10.2"}
	changes := &types.TopologyChanges{Instance: "lab", Basis: topology.BasisSaved, Class: topology.ChangeNone, Items: []types.TopologyChange{
		{Class: topology.ChangeNone, Path: "validators.a.users.u.rights", Before: "CanReadAs", Reason: "no longer declares CanReadAs; the existing grant stays"},
	}}
	var out bytes.Buffer
	printTopologyPlan(&out, "", plan, changes)
	got := out.String()
	if !strings.Contains(got, "Differences from instance lab that need no action:\n") || !strings.Contains(got, "no longer declares CanReadAs") {
		t.Errorf("output:\n%s", got)
	}
	if strings.Contains(got, "Compared with built-in profile") || strings.Contains(got, "Changes against") {
		t.Errorf("a saved basis with no action printed as inferred or actionable:\n%s", got)
	}
}
