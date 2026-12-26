package main

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/scripts/dune/internal/dunetest"
)

func TestRepositoryKeepsItsOwnershipRules(t *testing.T) {
	root := "../../.."
	invalidateTestCacheOnNewFiles(t, filepath.Join(root, "internal"))
	violations, err := check(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) > 0 {
		t.Errorf("ownership rules broken; see go run ./scripts/dune/check -h\n%s", strings.Join(violations, "\n"))
	}
}

func invalidateTestCacheOnNewFiles(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(_ string, _ fs.DirEntry, err error) error { return err })
	if err != nil {
		t.Fatal(err)
	}
}

var fixture = map[string]string{
	"go.mod": "module example.com/fixture\n\ngo 1.26\n",
	"internal/platform/api/types/types.go": `package types

type Operation string
`,
	"internal/platform/progress/progress.go": `package progress

import "example.com/fixture/internal/platform/api/types"

type Step struct{ Name string }

type Operation struct {
	Name  types.Operation
	Steps []Step
}

var StepPreflight = Step{Name: "preflight"}
`,
	"internal/platform/registry/state.go": `package registry

type State struct {
	Name     string
	Topology *Topology
}

type Topology struct{ Participants []Participant }

type Participant struct{ Port int }
`,
	"internal/features/up/feature.go": `package up

import "example.com/fixture/internal/platform/progress"

func Feature() []progress.Operation { return []progress.Operation{operation} }
`,
	"internal/features/up/up.go": `package up

import (
	"example.com/fixture/internal/platform/progress"
	"example.com/fixture/internal/platform/registry"
)

const (
	ProfileMetrics = "metrics"
	ProfileCharts  = "charts"
)

var operation = progress.Operation{Name: "up", Steps: []progress.Step{progress.StepPreflight}}

func Ports(s *registry.State) (string, []int) {
	var ports []int
	for _, p := range s.Topology.Participants {
		ports = append(ports, p.Port)
	}
	return s.Name, ports
}
`,
	"internal/features/backup/feature.go": `package backup

import "example.com/fixture/internal/platform/progress"

func Feature() []progress.Operation {
	return []progress.Operation{{Name: "backup", Steps: []progress.Step{progress.StepPreflight, {Name: "dump"}}}}
}
`,
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name string
		file string
		body string
		want string
	}{
		{name: "clean module"},
		{
			name: "step only one feature uses",
			file: "internal/platform/progress/dump.go",
			body: "package progress\n\nvar StepDump = Step{Name: \"dump\"}\n",
			want: "internal/platform/progress/dump.go:3: StepDump is used by 0 feature(s)",
		},
		{
			name: "operation name in the shared types",
			file: "internal/platform/api/types/operations.go",
			body: "package types\n\nconst OperationBackup Operation = \"backup\"\n",
			want: "internal/platform/api/types/operations.go:3: OperationBackup is used by 0 feature(s)",
		},
		{
			name: "operation missing from feature.go",
			file: "internal/features/backup/restore.go",
			body: "package backup\n\nimport \"example.com/fixture/internal/platform/progress\"\n\nvar restore = progress.Operation{Name: \"restore\"}\n",
			want: "internal/features/backup/restore.go:5: restore is not listed in Operations",
		},
		{
			name: "nested state field only the registry touches",
			file: "internal/platform/registry/state.go",
			body: "package registry\n\ntype State struct {\n\tName string\n\tTopology *Topology\n\tHost *Host\n}\n\ntype Topology struct{ Participants []Participant }\n\ntype Participant struct{ Port int }\n\ntype Host struct{ Kind string }\n\nfunc fill(s *State) { s.Host = &Host{Kind: \"local\"} }\n",
			want: "internal/platform/registry/state.go:6: State.Host is stored in state.json",
		},
		{
			name: "list retyping a feature's constants",
			file: "internal/platform/registry/profiles.go",
			body: "package registry\n\nvar sidecars = []string{\"metrics\", \"charts\"}\n",
			want: "internal/platform/registry/profiles.go:3: the list retypes up.ProfileMetrics, up.ProfileCharts",
		},
		{
			name: "list with a name nobody declares",
			file: "internal/platform/registry/profiles.go",
			body: "package registry\n\nvar sidecars = []string{\"metrics\", \"other\"}\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for name, body := range fixture {
				dunetest.WriteFile(t, filepath.Join(root, name), body)
			}
			if tc.file != "" {
				dunetest.WriteFile(t, filepath.Join(root, tc.file), tc.body)
			}
			violations, err := check(root)
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Join(violations, "\n")
			if tc.want == "" && got != "" {
				t.Errorf("unexpected violations:\n%s", got)
			}
			if !strings.Contains(got, tc.want) {
				t.Errorf("violations = %q, want one containing %q", got, tc.want)
			}
		})
	}
}

func TestCheckFailsWhenAGuardedTypeMoves(t *testing.T) {
	root := t.TempDir()
	for name, body := range fixture {
		dunetest.WriteFile(t, filepath.Join(root, name), body)
	}
	dunetest.WriteFile(t, filepath.Join(root, "internal/platform/registry/state.go"), "package registry\n")
	dunetest.WriteFile(t, filepath.Join(root, "internal/features/up/up.go"), "package up\n\nimport \"example.com/fixture/internal/platform/progress\"\n\nvar operation = progress.Operation{Name: \"up\", Steps: []progress.Step{progress.StepPreflight}}\n")
	if _, err := check(root); err == nil || !strings.Contains(err.Error(), "internal/platform/registry declares no type State") {
		t.Errorf("err = %v, want it to name the missing type", err)
	}
}
