package topology

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/admin"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/snapshot"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
)

const (
	proposalFixture  = "hyphenated-keys-splice-0.8.yaml"
	proposalVersion  = "splice: 0.8.3\n"
	proposalPackages = "   - dar: deps/token-standard.dar\n     uploadTo: [validator-1, validator-2]\n"
	acceptanceSync   = "private-sync-1"
	exampleVersion   = "splice: 0.10.2\n"
)

var acceptanceExample = filepath.Join("..", "..", "examples", "topology", "project-and-dar")

func proposalYAML(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "topology", "testdata", proposalFixture))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), proposalVersion) != 1 || !strings.HasSuffix(string(raw), proposalPackages) {
		t.Fatalf("%s no longer has one %q line and ends with the token-standard package", proposalFixture, strings.TrimSpace(proposalVersion))
	}
	return string(raw)
}

func damlcVersion() string {
	return cmp.Or(os.Getenv("DEVKIT_E2E_TOPOLOGY_DAMLC"), "3.5.2")
}

func writeDamlProject(t *testing.T, dir, name, module, source string, buildOptions ...string) {
	t.Helper()
	yaml := "name: " + name + "\nsource: daml\nversion: 1.0.0\ndependencies:\n  - daml-prim\n  - daml-stdlib\ncomponents:\n  - damlc:" + damlcVersion() + "\n"
	if len(buildOptions) > 0 {
		yaml += "build-options: [" + strings.Join(buildOptions, ", ") + "]\n"
	}
	files := map[string]string{"daml.yaml": yaml, filepath.Join("daml", module+".daml"): source}
	for file, content := range files {
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func copyExample(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		switch {
		case d.IsDir() && d.Name() == ".daml":
			return filepath.SkipDir
		case d.IsDir():
			return os.MkdirAll(filepath.Join(to, rel), 0o755)
		case filepath.Ext(path) == ".dar":
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if d.Name() == "daml.yaml" {
			data = bytes.ReplaceAll(data, []byte("damlc:3.5.2"), []byte("damlc:"+damlcVersion()))
		}
		return os.WriteFile(filepath.Join(to, rel), data, 0o644)
	})
	if err != nil {
		t.Fatalf("copy %s: %v", from, err)
	}
}

func dpm(t *testing.T, dir string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "dpm", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("dpm %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
}

func acceptanceWorkspace(t *testing.T, tag string) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("dpm"); err != nil {
		t.Fatal("the acceptance gate builds Daml projects: put dpm on PATH")
	}
	dir := filepath.Join(t.TempDir(), filepath.Base(acceptanceExample))
	copyExample(t, acceptanceExample, dir)
	dpm(t, filepath.Join(dir, "deps", "token-standard"), "build", "-o", "../token-standard.dar")
	raw, err := os.ReadFile(filepath.Join(dir, "localnet.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), exampleVersion) != 1 {
		t.Fatalf("%s/localnet.yaml no longer has one %q line", acceptanceExample, strings.TrimSpace(exampleVersion))
	}
	return dir, strings.Replace(string(raw), exampleVersion, "splice: "+tag+"\n", 1)
}

func recordVerify(t *testing.T, name, when string, code int, report types.CheckReport) {
	t.Helper()
	dir := resultsDir()
	if dir == "" {
		return
	}
	record := map[string]any{"instance": name, "when": when, "exit_code": code, "failed": failedChecks(report), "report": report}
	b, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	file := name + "-verify-" + strings.ReplaceAll(when, " ", "-") + ".json"
	if err := os.WriteFile(filepath.Join(dir, file), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func verifyReport(t *testing.T, name string) (int, types.CheckReport) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var out, errw bytes.Buffer
	code := localnet.RunTopologyVerify(ctx, &out, &errw, localnet.TopologyVerifyOptions{Name: name, Format: "json"})
	var report types.CheckReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("verify exited %d without a JSON report: %v\n%s\n%s", code, err, out.String(), errw.String())
	}
	return code, report
}

func failedChecks(r types.CheckReport) []string {
	var ids []string
	for _, c := range r.Results {
		if c.Status == types.CheckFail {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

func requireVerified(t *testing.T, name, when string) types.CheckReport {
	t.Helper()
	code, report := verifyReport(t, name)
	recordVerify(t, name, when, code, report)
	if code != localnet.ExitSuccess || len(failedChecks(report)) != 0 {
		t.Fatalf("%s: verify exited %d, failed %v", when, code, failedChecks(report))
	}
	return report
}

func setVetting(t *testing.T, st *registry.State, node, main, sync string, vet bool) {
	t.Helper()
	p, err := participants.Resolve(st, node)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	client, err := admin.Connect(ctx, admin.Config{Host: fmt.Sprintf("localhost:%d", p.Ports[registry.PortAdmin]), Token: p.Auth.JWT})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	req := darops.VettingRequest{State: st, Participant: node, MainID: main, Synchronizers: []string{sync}, Vet: vet}
	if _, err := darops.UpdateVetting(ctx, client.Package, darops.DialLedgerVetter, req); err != nil {
		t.Fatalf("vet=%v %s on %s@%s: %v", vet, main, node, sync, err)
	}
}

func requireNoDuplicateConfig(t *testing.T, in *instance, when string) {
	t.Helper()
	out, err := in.s.dc(2*time.Minute, "logs", "--no-color", "splice")
	if err != nil {
		t.Fatalf("%s: splice logs: %v", when, err)
	}
	if strings.Contains(string(out), "must be unique") {
		t.Fatalf("%s: the splice app reports duplicated configuration", when)
	}
}

type failedStep struct {
	localnet.Progress
	step  localnet.Step
	cause error
}

func (f *failedStep) FailStep(step localnet.Step, summary string, cause error) {
	f.step, f.cause = step, cause
	f.Progress.FailStep(step, summary, cause)
}

func TestAcceptanceGates(t *testing.T) {
	requireTopologyE2E(t)
	verbatim := topology.Check([]byte(proposalYAML(t)), topology.CheckOptions{})
	if verbatim.Valid || len(verbatim.Issues) != 1 || verbatim.Issues[0].Line != 4 || !strings.Contains(verbatim.Issues[0].Message, "0.8.3 cannot be used with topology files") {
		t.Fatalf("the verbatim proposal must fail on its version line alone: %+v", verbatim.Issues)
	}
	for _, tag := range spliceTags() {
		t.Run(tag, func(t *testing.T) {
			name := "topo-acc" + strings.ReplaceAll(tag, ".", "")
			dir, file := acceptanceWorkspace(t, tag)
			in := newInstance(t, name, tag)
			opts := topologyUp(name, file)
			opts.Topology.Dirs = []string{dir}
			st := in.mustUp(opts)
			matrix := map[string][]string{"validator-1": {"global", acceptanceSync}, "validator-2": {"global", acceptanceSync}}
			requireConnectivity(t, in.s, st, matrix)
			requireHosted(t, st, "validator-1", "alice", []string{"global", acceptanceSync})
			requireHosted(t, st, "validator-2", "charlie", []string{"global", acceptanceSync})
			assets := filepath.Join(dir, ".daml", "dist", "assets-1.0.0.dar")
			requireVetted(t, st, "validator-1", assets, []string{"global", acceptanceSync})
			requireVetted(t, st, "validator-2", filepath.Join(dir, "deps", "token-standard.dar"), []string{"global", acceptanceSync})

			report := requireVerified(t, name, "after up")
			cell := "declared.vetting." + filepath.Base(dir) + ".validator-1." + acceptanceSync
			if !slices.ContainsFunc(report.Results, func(c types.CheckResult) bool { return c.ID == cell }) {
				t.Fatalf("no %s check in %d checks", cell, len(report.Results))
			}
			dar, err := provision.OpenDAR(assets)
			if err != nil {
				t.Fatal(err)
			}
			setVetting(t, st, "validator-1", dar.Main, acceptanceSync, false)
			code, report := verifyReport(t, name)
			recordVerify(t, name, "after unvetting", code, report)
			if code != localnet.ExitCheckFailed || !slices.Equal(failedChecks(report), []string{cell}) {
				t.Fatalf("after unvetting %s: verify exited %d, failed %v", cell, code, failedChecks(report))
			}
			ctx, cancel := lifecycleContext()
			defer cancel()
			if code := localnet.RunTopologyApply(ctx, progressFor(t), &localnet.TopologyApplyOptions{Name: name, Phase: "vetting"}); code != localnet.ExitSuccess {
				t.Fatalf("topology apply --phase vetting exited %d", code)
			}
			requireVerified(t, name, "after the vetting phase ran again")

			if code := in.restart(); code != localnet.ExitSuccess {
				t.Fatalf("restart exited %d", code)
			}
			requireVerified(t, name, "after restart")
			requireNoDuplicateConfig(t, in, "after restart")

			archive := filepath.Join(t.TempDir(), name+".tgz")
			if code := snapshot.RunSnapshotWithProgress(ctx, progressFor(t), name, archive); code != localnet.ExitSuccess {
				t.Fatalf("snapshot exited %d", code)
			}
			in.down()
			if code := snapshot.RunRestoreWithProgress(ctx, progressFor(t), name, archive, false); code != localnet.ExitSuccess {
				t.Fatalf("restore exited %d", code)
			}
			if code := localnet.RunStart(ctx, progressFor(t), logWriter{t}, logWriter{t}, &localnet.StartOptions{Name: name}); code != localnet.ExitSuccess {
				t.Fatalf("start after restore exited %d", code)
			}
			requireVerified(t, name, "after snapshot and restore")

			if code := localnet.RunTopologyApply(ctx, progressFor(t), &localnet.TopologyApplyOptions{Name: name}); code != localnet.ExitSuccess {
				t.Fatalf("topology apply of the saved file exited %d", code)
			}
			for k, a := range reportActions(provisionReport(t, in.state())) {
				if a != provision.ActionExists {
					t.Errorf("apply replay: %s %s, want exists", k, a)
				}
			}
			in.downAndStart()
			requireVerified(t, name, "after down and start")
			requireNoDuplicateConfig(t, in, "after down and start")

			writeDamlProject(t, filepath.Join(dir, "broken"), "broken-assets", "Asset", gateAssetsModule, "--target=2.dev")
			broken := topologyUp(name, file+"   - project: broken\n     uploadTo: [validator-2]\n")
			broken.Topology.Dirs = []string{dir}
			in.down()
			if rec, code := in.failingUp(broken); code != localnet.ExitRuntimeFailure || rec.step != localnet.StepProvision {
				t.Fatalf("up with a DAR the participant rejects exited %d at %q, want %d at %q", code, rec.step, localnet.ExitRuntimeFailure, localnet.StepProvision)
			}
			settle(t)
		})
	}
}
