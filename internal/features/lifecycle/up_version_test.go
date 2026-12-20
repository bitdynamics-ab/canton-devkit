package lifecycle

import (
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

const priorTestVersion = "0.10.2"

func seedStopped(t *testing.T, name, version string) {
	t.Helper()
	seeded := registry.NewState(name, version)
	seeded.Status = registry.StatusStopped
	seeded.ComposeProject = "canton-" + name
	if err := registry.Write(seeded); err != nil {
		t.Fatalf("seed stopped instance: %v", err)
	}
}

func readSpliceVersion(t *testing.T, name string) string {
	t.Helper()
	s, err := registry.Read(name)
	if err != nil {
		t.Fatalf("registry.Read: %v", err)
	}
	return s.SpliceVersion
}

func TestRunUp_KeepsTheInstanceVersionWhenNoneRequested(t *testing.T) {
	if priorTestVersion == splice.LatestAlias {
		t.Fatalf("priorTestVersion %s must differ from the latest alias", priorTestVersion)
	}
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	name := "keep-version"
	seedStopped(t, name, priorTestVersion)

	code, output := runUpVersionWithStub(t, name, "", &composeRunnerStub{})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d, want ExitSuccess\n%s", code, output)
	}
	if got := readSpliceVersion(t, name); got != priorTestVersion {
		t.Errorf("SpliceVersion = %q, want the instance's own %q", got, priorTestVersion)
	}
	if !strings.Contains(output, "kept from the previous up") {
		t.Errorf("output does not say the version was kept:\n%s", output)
	}
	if strings.Contains(output, "reuses that instance's database") {
		t.Errorf("keeping the same version must not warn about a version change:\n%s", output)
	}
}

func TestRunUp_NewInstanceWithoutVersionUsesLatest(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	name := "fresh-latest"
	code, output := runUpVersionWithStub(t, name, "", &composeRunnerStub{})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d, want ExitSuccess\n%s", code, output)
	}
	if got := readSpliceVersion(t, name); got != splice.LatestAlias {
		t.Errorf("SpliceVersion = %q, want latest alias %q", got, splice.LatestAlias)
	}
	if strings.Contains(output, "kept from the previous up") {
		t.Errorf("a new instance has no previous version to keep:\n%s", output)
	}
}

func TestRunUp_ExplicitVersionChangeWarns(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	name := "switch-version"
	seedStopped(t, name, priorTestVersion)

	code, output := runUpVersionWithStub(t, name, splice.LatestAlias, &composeRunnerStub{})
	if code != exitcode.ExitSuccess {
		t.Fatalf("RunUp = %d, want ExitSuccess\n%s", code, output)
	}
	if got := readSpliceVersion(t, name); got != splice.LatestAlias {
		t.Errorf("SpliceVersion = %q, want the requested %q", got, splice.LatestAlias)
	}
	if !strings.Contains(output, "was created with Splice "+priorTestVersion) {
		t.Errorf("switching versions did not warn:\n%s", output)
	}
}

func TestVersionRequestFor(t *testing.T) {
	existing := &registry.State{SpliceVersion: "0.10.4"}
	cases := []struct {
		name     string
		opts     UpOptions
		existing *registry.State
		want     versionRequest
	}{
		{"new instance, no version", UpOptions{}, nil, versionRequest{}},
		{"new instance, explicit", UpOptions{Version: "0.10.2"}, nil, versionRequest{tag: "0.10.2"}},
		{"new instance, uncurated opt-in", UpOptions{Version: "0.10.5", AllowUncurated: true}, nil, versionRequest{tag: "0.10.5", allowUncurated: true}},
		{"existing, no version", UpOptions{}, existing, versionRequest{tag: "0.10.4", reused: true, allowUncurated: true}},
		{"existing, same version", UpOptions{Version: "0.10.4"}, existing, versionRequest{tag: "0.10.4", allowUncurated: true}},
		{"existing, other version", UpOptions{Version: "0.10.2"}, existing, versionRequest{tag: "0.10.2"}},
		{"existing without a version", UpOptions{}, &registry.State{}, versionRequest{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := versionRequestFor(&c.opts, c.existing); got != c.want {
				t.Errorf("versionRequestFor = %+v, want %+v", got, c.want)
			}
		})
	}
}
