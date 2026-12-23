package render

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
)

const goldenRoot = "/devkit/data/lab/localnetconfig"

var majorTags = map[string]string{"0.9": "0.9.4", "0.10": "0.10.2", "0.11": "0.11.0"}

var goldenCases = []struct {
	name string
	src  string
}{
	{"generated-validators", `validators:
  - name: trader
  - name: bank-a
`},
	{"roles-off", `validators: [{name: app-provider}]
`},
	{"dvp-lab", `dedicatedSynchronizers:
  app-synchronizer: {}
  settlement: {}
validators:
  - name: app-provider
    synchronizers: [{name: app-synchronizer}]
  - name: app-user
    synchronizers: [{name: app-synchronizer}]
  - name: trader
    synchronizers: [{name: settlement, priority: 1}, {name: app-synchronizer}]
  - name: issuer
    synchronizers: [{name: settlement}]
`},
	{"priorities", `dedicatedSynchronizers: {app-synchronizer: {}}
validators:
  - {name: app-provider, synchronizers: [{name: app-synchronizer, priority: 2}]}
  - {name: app-user, synchronizers: [{name: app-synchronizer}]}
`},
	{"sv-synchronizers", `dedicatedSynchronizers: {app-synchronizer: {}}
sv: {synchronizers: [{name: app-synchronizer}]}
validators:
  - {name: app-provider, synchronizers: [{name: app-synchronizer}]}
  - {name: app-user, synchronizers: [{name: app-synchronizer}]}
`},
	{"upstream-multi-sync", `dedicatedSynchronizers: {app-synchronizer: {}}
validators:
  - {name: app-provider, synchronizers: [{name: app-synchronizer}]}
  - {name: app-user, synchronizers: [{name: app-synchronizer}]}
`},
	{"builtin", `validators: [{name: app-provider}, {name: app-user}]
`},
	{"synchronizer-alias", `dedicatedSynchronizers: {settlement: {alias: private}}
validators:
  - {name: app-provider}
  - {name: trader, synchronizers: [{name: settlement, priority: 1}]}
  - {name: issuer, synchronizers: [{name: settlement}]}
`},
	{"roles-off-multi-sync", `dedicatedSynchronizers: {app-synchronizer: {}}
validators: [{name: app-provider, synchronizers: [{name: app-synchronizer}]}]
`},
}

func planFor(t *testing.T, tag, src string) *types.LocalNetConfigPlan {
	t.Helper()
	return planAfter(t, tag, src, nil)
}

func planAfter(t *testing.T, tag, src string, prior *types.LocalNetConfigPlan) *types.LocalNetConfigPlan {
	t.Helper()
	f, issues := localnetconfig.Parse([]byte("version: 1\nname: lab\nspliceVersion: " + tag + "\n" + src))
	if f == nil || localnetconfig.HasErrors(issues) {
		t.Fatalf("parse: %v", issues)
	}
	if issues := localnetconfig.Validate(f, localnetconfig.ValidateEnv{}); localnetconfig.HasErrors(issues) {
		t.Fatalf("validate: %v", issues)
	}
	plan, issues := localnetconfig.NewPlan(f, localnetconfig.PlanInput{Prior: prior})
	if localnetconfig.HasErrors(issues) {
		t.Fatalf("plan: %v", issues)
	}
	return plan
}

func upstreamFixture(t *testing.T) Upstream {
	t.Helper()
	alpha, err := os.ReadFile(filepath.Join("testdata", "upstream", "alpha.env"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := os.ReadFile(filepath.Join("testdata", "upstream", "resources.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return Upstream{AlphaEnv: alpha, Resources: res}
}

type summary struct {
	Files      map[string]string `json:"files"`
	OverlayEnv map[string]string `json:"overlay_env"`
	Profiles   []string          `json:"profiles"`
}

func renderedTree(r *Rendered) map[string][]byte {
	s := summary{Files: map[string]string{}, OverlayEnv: r.OverlayEnv, Profiles: r.Profiles}
	tree := map[string][]byte{}
	for _, f := range r.Files {
		s.Files[f.Path] = f.Mode.String()
		tree[f.Path] = f.Data
	}
	data, _ := json.MarshalIndent(s, "", "  ")
	tree["result.json"] = append(data, '\n')
	return tree
}

func readTree(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	tree := map[string][]byte{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		rel, _ := filepath.Rel(dir, path)
		tree[filepath.ToSlash(rel)] = data
		return err
	})
	if err != nil {
		t.Fatalf("read golden %s: %v (regenerate with DEVKIT_UPDATE_GOLDEN=1)", dir, err)
	}
	return tree
}

func writeTree(t *testing.T, dir string, tree map[string][]byte) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	for rel, data := range tree {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRenderGolden(t *testing.T) {
	up := upstreamFixture(t)
	for _, tc := range goldenCases {
		for major, tag := range majorTags {
			t.Run(tc.name+"/"+major, func(t *testing.T) {
				r, err := Render(planFor(t, tag, tc.src), goldenRoot, up)
				if err != nil {
					t.Fatal(err)
				}
				got := renderedTree(r)
				dir := filepath.Join("testdata", "golden", tc.name, major)
				if os.Getenv("DEVKIT_UPDATE_GOLDEN") == "1" {
					writeTree(t, dir, got)
				}
				want := readTree(t, dir)
				keys := func(m map[string][]byte) []string {
					out := make([]string, 0, len(m))
					for k := range m {
						out = append(out, k)
					}
					slices.Sort(out)
					return out
				}
				if !slices.Equal(keys(got), keys(want)) {
					t.Fatalf("files = %v, golden has %v (regenerate with DEVKIT_UPDATE_GOLDEN=1)", keys(got), keys(want))
				}
				for name, data := range got {
					if string(data) != string(want[name]) {
						t.Errorf("%s drifted (regenerate with DEVKIT_UPDATE_GOLDEN=1)\n--- got ---\n%s\n--- want ---\n%s", name, data, want[name])
					}
				}
			})
		}
	}
}

func TestRenderedConfigIsReplayable(t *testing.T) {
	up := upstreamFixture(t)
	for _, tc := range goldenCases {
		for _, tag := range majorTags {
			r, err := Render(planFor(t, tag, tc.src), goldenRoot, up)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range r.Files {
				if strings.Contains(string(f.Data), "+=") {
					t.Errorf("%s/%s/%s appends with +=, which the image entrypoint would repeat on every start", tc.name, tag, f.Path)
				}
			}
		}
	}
}

func TestRenderRefusesWhatItCannotRender(t *testing.T) {
	plan := planFor(t, "0.10.2", goldenCases[0].src)
	plan.Instance = ""
	if _, err := Render(plan, goldenRoot, Upstream{}); err == nil || !strings.Contains(err.Error(), "instance name") {
		t.Errorf("no instance: err = %v", err)
	}
	plan.Instance = "lab"
	for major, tag := range map[string]string{"0.8": "0.8.4", "0.12": "0.12.0"} {
		plan.SpliceVersion = tag
		want := "LocalNet config files cannot be rendered for Splice " + major + " (supported: 0.9, 0.10, 0.11)"
		if _, err := Render(plan, goldenRoot, Upstream{}); err == nil || err.Error() != want {
			t.Errorf("%s: err = %v", major, err)
		}
	}
}

func TestRenderWithoutUpstreamFiles(t *testing.T) {
	r, err := Render(planFor(t, "0.10.2", goldenCases[2].src), goldenRoot, Upstream{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.OverlayEnv[AlphaEnvVar]; ok {
		t.Errorf("overlay env = %v", r.OverlayEnv)
	}
	for _, f := range r.Files {
		if f.Path == AlphaEnv || (f.Path == ComposeFile && strings.Contains(string(f.Data), "mem_limit")) {
			t.Errorf("%s rendered without upstream input:\n%s", f.Path, f.Data)
		}
	}
}

func TestRenderEscapesADollarInTheDataDirectory(t *testing.T) {
	r, err := Render(planFor(t, "0.10.2", goldenCases[2].src), "/data/$HOME/lab/localnetconfig", Upstream{})
	if err != nil {
		t.Fatal(err)
	}
	compose := string(renderedTree(r)[ComposeFile])
	for _, path := range []string{"canton", "splice", NginxConf, ConsoleConf, ConsoleScript, ConsoleTokens} {
		if want := `source: "/data/$$HOME/lab/localnetconfig/` + path + `"`; !strings.Contains(compose, want) {
			t.Errorf("no %s in:\n%s", want, compose)
		}
	}
}

func TestRenderResetsARaisedPriority(t *testing.T) {
	const layout = "dedicatedSynchronizers: {app-synchronizer: {}}\nvalidators:\n  - {name: app-provider, synchronizers: [{name: app-synchronizer%s}]}\n  - {name: app-user, synchronizers: [{name: app-synchronizer}]}\n"
	for name, src := range map[string]string{
		"built-in layout":              layout,
		"with a global-only validator": layout + "  - {name: trader}\n",
	} {
		t.Run(name, func(t *testing.T) {
			raised := planFor(t, "0.10.2", strings.Replace(src, "%s", ", priority: 10", 1))
			r, err := Render(planAfter(t, "0.10.2", strings.Replace(src, "%s", "", 1), raised), goldenRoot, Upstream{})
			if err != nil {
				t.Fatal(err)
			}
			reset := "`app-provider`.synchronizers.modify(\"app-synchronizer\", _.copy(priority = 0))"
			if !strings.Contains(string(renderedTree(r)[ConsoleScript]), reset) {
				t.Errorf("no %s resets the priority to 0; rendered %d files", ConsoleScript, len(r.Files))
			}
		})
	}
}

func TestScaleResourcesErrors(t *testing.T) {
	plan := planFor(t, "0.10.2", goldenCases[2].src)
	for _, tc := range []struct{ name, resources, want string }{
		{"yaml", "services: [", "read the upstream resource limits"},
		{"missing service", "services: {}", "have no entry for postgres"},
		{"bad limit", "services: {postgres: {mem_limit: lots}}", `the upstream memory limit for postgres: unsupported memory size "lots"`},
		{"no heap", "services: {postgres: {mem_limit: 2g}, canton: {mem_limit: 4g, environment: {_JAVA_OPTIONS: -Xms1g}}}", `set no -Xmx in megabytes: "-Xms1g"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Render(plan, goldenRoot, Upstream{Resources: []byte(tc.resources)})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestFilterAlphaEnvLeavesFilesWithoutParticipantLines(t *testing.T) {
	got := string(filterAlphaEnv([]byte("A=canton.parameters.x=yes\n"), []string{"sv", "trader"}))
	if got != "A=canton.parameters.x=yes\n" {
		t.Errorf("got %q", got)
	}
}

func TestExecutePanicsOnATemplateBug(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("no panic")
		}
	}()
	execute("missing.tmpl", view{})
}

func TestMaterialize(t *testing.T) {
	data := t.TempDir()
	dir := filepath.Join(data, localnetconfig.DirName)
	keep := filepath.Join(dir, "plan.json")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := planFor(t, "0.10.2", goldenCases[2].src)
	out, err := Materialize(Input{Plan: plan, DataDir: data, Upstream: upstreamFixture(t)})
	if err != nil {
		t.Fatal(err)
	}
	if out.Dir != dir || out.ComposeFile != filepath.Join(dir, ComposeFile) || out.OverlayEnv[AlphaEnvVar] != filepath.Join(dir, AlphaEnv) || !slices.Equal(out.Profiles, []string{"sv", "app-provider", "app-user", "swagger-ui", "multi-sync"}) {
		t.Errorf("output = %+v", out)
	}
	want, _ := Render(plan, dir, upstreamFixture(t))
	if len(out.Files) != len(want.Files) || len(want.Files) != len(owned) {
		t.Errorf("files = %v, want one of each: %v", out.Files, owned)
	}
	for _, f := range want.Files {
		path := filepath.Join(dir, f.Path)
		info, err := os.Stat(path)
		data, _ := os.ReadFile(path)
		if err != nil || info.Mode().Perm() != f.Mode || string(data) != string(f.Data) {
			t.Errorf("%s: mode %v, %v", f.Path, info, err)
		}
	}
	smaller, err := Materialize(Input{Plan: planFor(t, "0.10.2", goldenCases[1].src), DataDir: data})
	if err != nil {
		t.Fatal(err)
	}
	if smaller.OverlayEnv["APP_USER_PROFILE"] != "off" || !slices.Equal(smaller.Profiles, []string{"sv", "app-provider", "swagger-ui"}) {
		t.Errorf("output without app-user = %+v", smaller)
	}
	for _, f := range want.Files {
		if _, err := os.Stat(filepath.Join(dir, f.Path)); !os.IsNotExist(err) || len(smaller.Files) != 0 {
			t.Errorf("a re-render left %s behind: %v, %v", f.Path, smaller.Files, err)
		}
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "old" {
		t.Errorf("unowned file = %q, %v", b, err)
	}
}

func TestMaterializeUpstreamEquivalentWritesNothing(t *testing.T) {
	data := t.TempDir()
	out, err := Materialize(Input{Plan: planFor(t, "0.10.2", "validators: [{name: app-provider}, {name: app-user}]\n"), DataDir: data})
	if err != nil {
		t.Fatal(err)
	}
	if out.ComposeFile != "" || len(out.Files) != 0 || len(out.OverlayEnv) != 0 {
		t.Errorf("output = %+v", out)
	}
	if entries, _ := os.ReadDir(data); len(entries) != 0 {
		t.Errorf("data dir has %v", entries)
	}
}

func TestMaterializeErrors(t *testing.T) {
	plan := planFor(t, "0.10.2", goldenCases[0].src)
	if _, err := Materialize(Input{Plan: &types.LocalNetConfigPlan{}, DataDir: t.TempDir()}); err == nil {
		t.Error("render error not returned")
	}
	busy := t.TempDir()
	if err := os.MkdirAll(filepath.Join(busy, localnetconfig.DirName, ComposeFile, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Materialize(Input{Plan: plan, DataDir: busy}); err == nil || !strings.Contains(err.Error(), "remove stale "+ComposeFile) {
		t.Errorf("remove: err = %v", err)
	}
	blocked := t.TempDir()
	if err := os.MkdirAll(filepath.Join(blocked, localnetconfig.DirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, localnetconfig.DirName, "canton"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Materialize(Input{Plan: plan, DataDir: blocked}); err == nil || !strings.Contains(err.Error(), "create ") {
		t.Errorf("mkdir: err = %v", err)
	}
	unwritable := t.TempDir()
	if err := os.MkdirAll(filepath.Join(unwritable, localnetconfig.DirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(unwritable, localnetconfig.DirName, "canton"), 0o555); err != nil {
		t.Fatal(err)
	}
	if _, err := Materialize(Input{Plan: plan, DataDir: unwritable}); err == nil || !strings.Contains(err.Error(), "write ") {
		t.Errorf("write: err = %v", err)
	}
}
