package lifecycle

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile/darfiletest"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
)

func damlProjectDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "daml.yaml"), []byte("name: settlement\nversion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	darfiletest.Write(t, filepath.Join(dir, ".daml", "dist", "settlement-1.0.0.dar"))
	return dir
}

func projectUp(name string, project localnetconfig.DamlProject) *UpOptions {
	in := labInput(labConfig)
	in.Project = project
	return &UpOptions{Name: name, Config: in}
}

func plannedProjects(t *testing.T, name string) []string {
	t.Helper()
	var dirs []string
	for _, p := range savedPlanFor(t, name).Packages {
		dirs = append(dirs, p.Path)
	}
	return dirs
}

func TestRunUp_UsesAndKeepsTheDamlProjectItStartedFrom(t *testing.T) {
	u := newConfigUp(t)
	dir := damlProjectDir(t)
	rec := &upRecorder{}
	if code := u.run(rec, projectUp("proj", localnetconfig.DamlProject{Dir: dir, Default: true})); code != exitcode.ExitSuccess {
		t.Fatalf("up under dpm = %d: %s: %s", code, rec.summary, rec.cause)
	}
	state := readState(t, "proj")
	if state.Topology.DamlProject != dir || !state.Topology.DamlProjectDefault {
		t.Fatalf("saved project = %q default %v", state.Topology.DamlProject, state.Topology.DamlProjectDefault)
	}
	if got := plannedProjects(t, "proj"); !slices.Equal(got, []string{dir}) {
		t.Fatalf("planned packages = %v, want the project", got)
	}

	for what, opts := range map[string]*UpOptions{
		"replay":                 {Name: "proj", Version: state.SpliceVersion},
		"the file, outside dpm":  projectUp("proj", localnetconfig.DamlProject{}),
		"the file, from another": projectUp("proj", localnetconfig.DamlProject{Dir: damlProjectDir(t)}),
	} {
		rec := &upRecorder{}
		if code := u.run(rec, opts); code != exitcode.ExitSuccess {
			t.Fatalf("%s = %d: %s: %s", what, code, rec.summary, rec.cause)
		}
		if got := plannedProjects(t, "proj"); !slices.Equal(got, []string{dir}) {
			t.Errorf("%s planned %v, want the instance's project", what, got)
		}
		if rec.finished[progress.StepPlan] != "2 generated validators · 0 dedicated synchronizers · changes: none" {
			t.Errorf("%s: plan detail %q", what, rec.finished[progress.StepPlan])
		}
	}

	r := planReportFor(labConfig, "proj")
	if !r.Valid || r.Changes == nil || r.Changes.Class != localnetconfig.ChangeNone || len(r.Plan.Packages) != 1 {
		t.Errorf("plan outside dpm compared with the instance: %+v %+v", r.Issues, r.Changes)
	}
}

func TestRunUp_WithoutPackagesOutsideDpmPlansNone(t *testing.T) {
	u := newConfigUp(t)
	rec := &upRecorder{}
	if code := u.run(rec, projectUp("plain", localnetconfig.DamlProject{Dir: damlProjectDir(t)})); code != exitcode.ExitSuccess {
		t.Fatalf("up = %d: %s: %s", code, rec.summary, rec.cause)
	}
	if got := plannedProjects(t, "plain"); len(got) != 0 {
		t.Errorf("planned %v, want no packages", got)
	}
}

func TestRunUp_KeepsTheDamlProjectWhenItsFolderIsGone(t *testing.T) {
	u := newConfigUp(t)
	dir := damlProjectDir(t)
	in := labInput(labConfig + "packages: project\n")
	in.Project = localnetconfig.DamlProject{Dir: dir}
	u.mustRun(&UpOptions{Name: "proj", Config: in})
	moveAway(t, dir)
	markStopped(t, "proj")
	rec := u.mustRun(&UpOptions{Name: "proj"})
	if !rec.warnedOf("package settlement stays as the last up left it") {
		t.Errorf("warnings %q", rec.warnings)
	}
	if got := savedPlanFor(t, "proj").Packages; len(got) != 1 || got[0].Name != "settlement" || got[0].Path != dir {
		t.Errorf("planned %+v", got)
	}
}
