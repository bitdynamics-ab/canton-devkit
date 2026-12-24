package lifecycle

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
)

func (u *configUp) snapshotOf(name string) string {
	u.t.Helper()
	state, err := registry.ReadWithDataDir(name)
	if err != nil {
		u.t.Fatal(err)
	}
	header := types.Snapshot{
		Instance:      name,
		SpliceVersion: state.SpliceVersion,
		Identity:      name,
		Fingerprint:   state.Topology.Fingerprint,
		Profiles:      state.Profiles,
		Database:      &types.SnapshotDatabase{Engine: "postgresql", PostgresImage: "postgres:18.6-trixie", User: "cnadmin", VolumeSuffix: "postgres"},
	}
	if err := snapshotfile.RecordConfig(state, &header); err != nil {
		u.t.Fatal(err)
	}
	dir := u.t.TempDir()
	dump, archive := filepath.Join(dir, "dump.sql"), filepath.Join(dir, name+".tgz")
	sql := []byte("-- dump of " + name + "\n")
	if err := os.WriteFile(dump, sql, 0o600); err != nil {
		u.t.Fatal(err)
	}
	f, err := os.Create(archive)
	if err != nil {
		u.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := snapshotfile.Write(f, header, state, dump, int64(len(sql))); err != nil {
		u.t.Fatal(err)
	}
	return archive
}

func restoreInto(t *testing.T, name, src string) {
	t.Helper()
	if err := RestoreState(name, func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
		archive, err := snapshotfile.Open(snapshotfile.Source{Path: src})
		if err != nil {
			return nil, nil, err
		}
		defer archive.Close()
		state, err := archive.State()
		if err != nil {
			return nil, nil, err
		}
		existing, err := registry.Read(name)
		if err != nil {
			return nil, nil, err
		}
		state.Identity = state.Name
		state.Name, state.ComposeProject, state.Status, state.Ports = name, "canton-"+name, registry.StatusStopped, existing.Ports
		return state, archive.Config, startLoad()
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreState_BringsTheConfigOfTheSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name     string
		change   func(*registry.State)
		failed   string
		after    string
		target   string
		recreate bool
	}{
		{name: "the same file", target: "lab"},
		{name: "a later party", target: "lab", after: strings.Replace(provisionedLab, "[{hint: issuer}]", "[{hint: issuer}, {hint: bob}]", 1), recreate: true},
		{name: "another instance", target: "clone", recreate: true},
		{name: "a --recreate that did not finish", target: "lab", change: func(s *registry.State) { s.RemovalPending = true }, recreate: true},
		{name: "an up that did not finish", target: "lab", change: func(s *registry.State) { s.Topology.ApplyPending = true }, recreate: true},
		{name: "a load that failed", target: "lab", change: func(s *registry.State) { s.RestorePending = true }, recreate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := newConfigUp(t)
			u.mustUp("lab", provisionedLab)
			src, plan := u.snapshotOf("lab"), savedPlanFor(t, "lab")
			if tc.target != "lab" {
				u.mustUp(tc.target, "dedicatedSynchronizers: {settlement: {}}\n"+labConfig)
			}
			if tc.after != "" {
				u.mustUp("lab", tc.after)
			}
			markStopped(t, tc.target)
			s := readState(t, tc.target)
			composeFiles := s.ComposeFiles
			if tc.change != nil {
				tc.change(s)
				writeState(t, s)
			}

			restoreInto(t, tc.target, src)

			s = readState(t, tc.target)
			if s.RecreateContainers != tc.recreate || s.RestorePending || s.RemovalPending || localnetconfig.Unapplied(s) {
				t.Errorf("recreate %v, restore pending %v, removal pending %v, %s", s.RecreateContainers, s.RestorePending, s.RemovalPending, appliedPlan(s))
			}
			if got := savedPlanFor(t, tc.target); got.Digest != plan.Digest || savedCopy(t, tc.target) != provisionedLab || s.Topology.Digest != plan.Digest {
				t.Errorf("plan %s, topology %+v, file %q", got.Digest, s.Topology, savedCopy(t, tc.target))
			}
			for _, file := range []string{localnetconfig.ProvisionFile, localnetconfig.VerifyFile} {
				if fileExists(filepath.Join(configDir(tc.target), file)) {
					t.Errorf("%s of the replaced ledger is still there", file)
				}
			}
			if s.DataDir != registry.DataDirFor(tc.target) || !slices.Equal(s.ComposeFiles, composeFiles) {
				t.Errorf("data dir %s, compose files %v", s.DataDir, s.ComposeFiles)
			}

			calls := recordProjectCalls(t)
			u.mustRun(&UpOptions{Name: tc.target})
			s = readState(t, tc.target)
			got := savedPlanFor(t, tc.target)
			if s.Status != registry.StatusRunning || s.RecreateContainers || s.Topology.Applied != got.Digest || calls.removed != nil {
				t.Errorf("up after the restore: %s, removed %v", appliedPlan(s), calls.removed)
			}
			for _, n := range plan.Nodes {
				if node := nodeNamed(got, n.Name); node.Slot != n.Slot || node.Ports != n.Ports {
					t.Errorf("%s moved to slot %d", n.Name, node.Slot)
				}
			}
			assertIdentity(t, "the restore", tc.target, "lab")
		})
	}
}

func TestRestoreState_DoesNotReachTheInstanceTheSnapshotWasTakenFrom(t *testing.T) {
	u := newConfigUp(t)
	lab := u.mustUp("lab", labConfig)
	src := u.snapshotOf("lab")
	stubPublishedPorts(t, func(_ string, internal int) (int, bool) { return internal + 30000, true })
	clone := u.mustUp("clone", strings.Replace(labConfig, "  - name: alpha\n", "", 1))
	markStopped(t, "clone")

	restoreInto(t, "clone", src)

	taken := slices.Collect(maps.Values(lab.Ports))
	restored := participants.List(readState(t, "clone"))
	for _, p := range restored {
		for api, port := range p.Ports {
			if slices.Contains(taken, port) || clone.Ports[registry.ParticipantPortKey(api, p.Name)] != port {
				t.Errorf("%s has the port %s=%d; lab has %v, clone %v", p.Name, api, port, lab.Ports, clone.Ports)
			}
		}
		if known := len(p.Ports) > 0; known != (p.Name != "alpha") {
			t.Errorf("%s has the ports %v", p.Name, p.Ports)
		}
	}
	if len(restored) != len(lab.Topology.Participants) {
		t.Errorf("participants %+v", restored)
	}
}

func TestRestoreState_APlainSnapshotTakesTheConfigAway(t *testing.T) {
	u := newConfigUp(t)
	u.mustUp("lab", provisionedLab)
	markStopped(t, "lab")
	if err := RestoreState("lab", func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error) {
		restored := registry.NewState("lab", configTag)
		restored.Topology = registry.BuiltinTopology(configTag, nil, nil, nil)
		restored.Status = registry.StatusStopped
		return restored, nil, startLoad()
	}); err != nil {
		t.Fatal(err)
	}
	s := readState(t, "lab")
	if localnetconfig.FromFile(s) || !s.RecreateContainers {
		t.Errorf("recreate %v, topology %+v", s.RecreateContainers, s.Topology)
	}
	if left, err := os.ReadDir(configDir("lab")); err != nil || slices.ContainsFunc(left, func(e os.DirEntry) bool {
		return slices.Contains([]string{localnetconfig.InputFile, localnetconfig.PlanFile, localnetconfig.ProvisionFile, localnetconfig.VerifyFile}, e.Name())
	}) {
		t.Errorf("left %v, %v", left, err)
	}
	if rec := u.mustRun(&UpOptions{Name: "lab"}); slices.Contains(rec.started, progress.StepLoadConfig) || slices.ContainsFunc(u.composeFiles, func(f string) bool { return strings.HasPrefix(f, configDir("lab")) }) {
		t.Errorf("up still uses the file: steps %v, compose files %v", rec.started, u.composeFiles)
	}
}
