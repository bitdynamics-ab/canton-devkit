package topology

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
)

const (
	bumpFrom = "0.9.2"
	bumpTo   = "0.9.4"
)

const bumpLab = `version: 1
spliceVersion: %s
dedicatedSynchronizers:
  abc: {}
validators:
  - name: project-a
    synchronizers: [{name: abc}]
`

var (
	bumpMatrix     = map[string][]string{"project-a": {"global", "abc"}}
	upstreamMatrix = map[string][]string{"app-provider": {"global", appSyncAlias}, "app-user": {"global", appSyncAlias}}
)

func causeText(rec *failedStep) string {
	if rec.cause == nil {
		return ""
	}
	return rec.cause.Error()
}

func TestSpliceBumpOnKeptData(t *testing.T) {
	requireTopologyE2E(t)

	t.Run("upstream profile", func(t *testing.T) {
		name := "gate-bumpup"
		profiles := []string{localnet.MultiSyncProfileName}
		in := newInstance(t, name, bumpFrom)
		st := in.mustUp(localnet.UpOptions{Version: bumpFrom, Profiles: profiles})
		before := requireConnectivity(t, in.s, st, upstreamMatrix)
		in.down()

		st = in.mustUp(localnet.UpOptions{Version: bumpTo, Profiles: profiles})
		if st.SpliceVersion != bumpTo {
			t.Fatalf("after up --version %s the instance runs Splice %s", bumpTo, st.SpliceVersion)
		}
		in.retarget(bumpTo)
		after := requireConnectivity(t, in.s, st, upstreamMatrix)
		if !maps.EqualFunc(before, after, maps.Equal) {
			t.Fatalf("the synchronizer ids changed across the bump:\nbefore %v\nafter  %v", before, after)
		}
		settle(t)
	})

	t.Run("topology", func(t *testing.T) {
		name := "gate-bumptopo"
		in := newInstance(t, name, bumpFrom)
		st := in.mustUp(topologyUp(name, fmt.Sprintf(bumpLab, bumpFrom)))
		requireConnectivity(t, in.s, st, bumpMatrix)
		in.down()

		bumped := topologyUp(name, fmt.Sprintf(bumpLab, bumpTo))
		rec, code := in.failingUp(bumped)
		if code != localnet.ExitUserError || rec.step != localnet.StepPlan || !strings.Contains(causeText(rec), "recreate  spliceVersion: changes the Splice version") {
			t.Fatalf("up -f with spliceVersion %s exited %d at %q: %s", bumpTo, code, rec.step, causeText(rec))
		}
		rec, code = in.failingUp(localnet.UpOptions{Version: bumpTo})
		if code != localnet.ExitUserError || rec.step != localnet.StepLoadTopology || !strings.Contains(causeText(rec), "the topology sets spliceVersion "+bumpFrom+", but Splice "+bumpTo+" was requested") {
			t.Fatalf("up --version %s exited %d at %q: %s", bumpTo, code, rec.step, causeText(rec))
		}
		if got := in.state().SpliceVersion; got != bumpFrom {
			t.Fatalf("a refused up moved the instance to Splice %s", got)
		}

		bumped.Recreate = true
		st = in.mustUp(bumped)
		if st.SpliceVersion != bumpTo {
			t.Fatalf("after --recreate the instance runs Splice %s, want %s", st.SpliceVersion, bumpTo)
		}
		in.retarget(bumpTo)
		requireConnectivity(t, in.s, st, bumpMatrix)
		settle(t)
	})
}
