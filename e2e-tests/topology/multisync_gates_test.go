package topology

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/cli/localnet/dar"
	cdkdar "github.com/bitdynamics-ab/canton-devkit/internal/dar"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

const gateLab = `version: 1
spliceVersion: %s
dedicatedSynchronizers:
  abc: {}
validators:
  - name: project-a
    synchronizers: [{name: abc, priority: 5}]
  - name: project-b
`

const gateVerifyScript = "val devkitFlag = SynchronizerTrustCertificate.ParticipantTopologyFeatureFlag.EnableMultiSynchronizer\n" +
	"require(`project-a`.synchronizers.config(\"abc\").exists(_.priority == 5), \"project-a is not registered on abc with priority 5\")\n" +
	"Seq(`project-a`).foreach { participant =>\n" +
	"  participant.synchronizers.list_connected().foreach { c =>\n" +
	"    val certs = participant.topology.synchronizer_trust_certificates.list(store = Some(TopologyStoreId.Synchronizer(c.synchronizerId)), filterUid = participant.id.filterString)\n" +
	"    require(certs.exists(_.item.featureFlags.contains(devkitFlag)), s\"${participant.name} lacks the multi-synchronizer flag on ${c.synchronizerAlias.unwrap}\")\n" +
	"    certs.foreach(cert => println(s\"devkit-cert ${participant.name} ${c.synchronizerAlias.unwrap} serial=${cert.context.serial} flags=${cert.item.featureFlags.mkString(\",\")}\"))\n" +
	"  }\n" +
	"}\n" +
	"println(\"devkit-verify: ok\")\n"

var (
	gateMatrix = map[string][]string{"project-a": {"global", "abc"}, "project-b": {"global"}}
	gateCerts  = []string{"project-a/abc", "project-a/global"}
)

type gateSnapshot struct {
	ids   map[string]map[string]string
	certs map[string]string
}

func (s *stack) tableCount(db string) (int, error) {
	out, err := s.dc(45*time.Second, "exec", "-T", "postgres", "psql", "-U", "cnadmin", "-d", db, "-tAc",
		"SELECT count(*) FROM information_schema.tables WHERE table_schema NOT IN ('pg_catalog', 'information_schema')")
	if err != nil {
		return 0, fmt.Errorf("psql %s: %v (%s)", db, err, strings.TrimSpace(string(out)))
	}
	return strconv.Atoi(strings.TrimSpace(string(out)))
}

func requireSynchronizerTables(t *testing.T, s *stack, plan *types.TopologyPlan) {
	t.Helper()
	for _, sync := range plan.Synchronizers {
		for _, db := range sync.Databases {
			n, err := s.tableCount(db)
			if err != nil {
				t.Fatal(err)
			}
			if n == 0 {
				t.Errorf("%s has no tables", db)
			}
			t.Logf("%s: %d tables", db, n)
		}
	}
}

func gateConsole(t *testing.T, s *stack) map[string]string {
	t.Helper()
	path := filepath.Join(s.dir, "gate-verify.sc")
	if err := os.WriteFile(path, []byte(gateVerifyScript), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := s.dc(10*time.Minute, "run", "--rm", "--no-deps", "-T", "-v", path+":/app/verify.sc:ro", "--entrypoint", "/bin/bash", multiSyncStartup,
		"-c", "sed 's#/app/app-synchronizer.sc#/app/verify.sc#' /app/entrypoint.sh > /tmp/verify-entrypoint.sh && bash /tmp/verify-entrypoint.sh")
	if err != nil || !strings.Contains(string(out), "devkit-verify: ok") {
		t.Fatalf("console verification: %v\n%s", err, tail(out, 40))
	}
	certs := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		i := strings.Index(line, "devkit-cert ")
		if i < 0 {
			continue
		}
		f := strings.Fields(line[i:])
		if len(f) < 4 {
			continue
		}
		key := f[1] + "/" + f[2]
		certs[key] = strings.TrimSpace(certs[key] + " " + strings.Join(f[3:], " "))
	}
	if got := slices.Sorted(maps.Keys(certs)); !slices.Equal(got, gateCerts) {
		t.Fatalf("trust certificates on %v, want %v", got, gateCerts)
	}
	return certs
}

func gateCheck(t *testing.T, in *instance, plan *types.TopologyPlan, what string) gateSnapshot {
	t.Helper()
	st := in.state()
	if st.Status != registry.StatusRunning {
		t.Fatalf("%s: status %s, want running", what, st.Status)
	}
	if err := in.s.exited0(multiSyncReady); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	requireGeneratedNodes(t, in.s, st, plan)
	snap := gateSnapshot{ids: requireConnectivity(t, in.s, st, gateMatrix), certs: gateConsole(t, in.s)}
	t.Logf("%s: priorities and flags hold; certificates %v", what, snap.certs)
	return snap
}

func requireSameSnapshot(t *testing.T, what string, want, got gateSnapshot) {
	t.Helper()
	for node, aliases := range want.ids {
		if !maps.Equal(aliases, got.ids[node]) {
			t.Errorf("%s: %s synchronizer ids changed: %v → %v", what, node, aliases, got.ids[node])
		}
	}
	if !maps.Equal(want.certs, got.certs) {
		t.Errorf("%s: trust certificates changed: %v → %v", what, want.certs, got.certs)
	}
}

type interruption struct {
	done   chan struct{}
	result chan string
}

func interruptBootstrap(t *testing.T, in *instance, after time.Duration) *interruption {
	ir := &interruption{done: make(chan struct{}), result: make(chan string, 1)}
	go func() { ir.result <- killWhenRunning(t, in.name, in.tag, after, ir.done) }()
	return ir
}

func (ir *interruption) stop() string {
	close(ir.done)
	return <-ir.result
}

func killWhenRunning(t *testing.T, name, tag string, after time.Duration, done <-chan struct{}) string {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var s *stack
	for {
		select {
		case <-done:
			return "not interrupted: the bootstrap never ran"
		case <-tick.C:
		}
		if s == nil {
			s, _, _ = stackFor(t, name, tag)
			continue
		}
		if st, err := s.state(multiSyncStartup); err != nil || st.Status != "running" {
			continue
		}
		select {
		case <-done:
			return "not interrupted: the command finished first"
		case <-time.After(after):
		}
		if st, err := s.state(multiSyncStartup); err != nil || st.Status != "running" {
			return fmt.Sprintf("not interrupted: the bootstrap finished within %s", after)
		}
		if out, err := s.dc(time.Minute, "kill", multiSyncStartup); err != nil {
			return fmt.Sprintf("not interrupted: kill failed: %v %s", err, tail(out, 5))
		}
		return fmt.Sprintf("killed the bootstrap %s after it started", after)
	}
}

func TestMultiSyncGates(t *testing.T) {
	requireTopologyE2E(t)
	for _, tag := range spliceTags() {
		t.Run(tag, func(t *testing.T) {
			name := "gate-ms" + strings.ReplaceAll(tag, ".", "")
			in := newInstance(t, name, tag)

			ir := interruptBootstrap(t, in, 8*time.Second)
			code := in.up(topologyUp(name, fmt.Sprintf(gateLab, tag)))
			outcome := ir.stop()
			t.Logf("first up: %s; exit %d", outcome, code)
			if !strings.HasPrefix(outcome, "killed") {
				t.Fatalf("the first bootstrap was not interrupted: %s", outcome)
			}
			if code == localnet.ExitSuccess {
				t.Fatalf("up returned 0 after its bootstrap was killed")
			}
			in.mustUp(localnet.UpOptions{})
			t.Logf("up recovered from a bootstrap killed before the synchronizer was initialised")

			st := in.state()
			plan := savedPlan(t, st)
			if st.Topology.Digest != plan.Digest {
				t.Fatalf("topology digest %s, saved plan %s", st.Topology.Digest, plan.Digest)
			}
			requireSynchronizerTables(t, in.s, plan)
			for _, svc := range []string{"canton", "splice"} {
				if err := in.s.healthy(svc); err != nil {
					t.Fatal(err)
				}
			}
			base := gateCheck(t, in, plan, "after up")

			if code := in.restart(); code != localnet.ExitSuccess {
				t.Fatalf("restart exited %d", code)
			}
			requireSameSnapshot(t, "restart", base, gateCheck(t, in, plan, "after restart"))

			in.downAndStart()
			requireSameSnapshot(t, "down and start", base, gateCheck(t, in, plan, "after down and start"))

			in.down()
			in.mustUp(localnet.UpOptions{})
			requireSameSnapshot(t, "down and up", base, gateCheck(t, in, plan, "after down and up"))

			ir = interruptBootstrap(t, in, 2*time.Second)
			code = in.restart()
			outcome = ir.stop()
			t.Logf("restart: %s; exit %d", outcome, code)
			if !strings.HasPrefix(outcome, "killed") {
				t.Fatalf("the re-run of the bootstrap was not interrupted: %s", outcome)
			}
			if code == localnet.ExitSuccess {
				t.Fatalf("restart returned 0 after its bootstrap was killed")
			}
			if got := in.state().Status; got == registry.StatusRunning {
				t.Fatalf("status after an interrupted bootstrap = %s", got)
			}
			in.mustUp(localnet.UpOptions{})
			t.Logf("up recovered from a bootstrap killed after the synchronizer was initialised")
			requireSameSnapshot(t, "interrupted re-run", base, gateCheck(t, in, plan, "after the interrupted re-run"))
			settle(t)
		})
	}
}

func newestDAR(t *testing.T, s *stack, prefix string) string {
	t.Helper()
	out := s.mustDC(time.Minute, "exec", "-T", "splice", "sh", "-c", "ls /app/splice-node/dars/"+prefix+"-*.dar")
	var dars []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			dars = append(dars, line)
		}
	}
	if len(dars) == 0 {
		t.Fatalf("the splice image ships no %s DAR", prefix)
	}
	sort.Slice(dars, func(i, j int) bool { return darVersionLess(dars[i], dars[j]) })
	local := filepath.Join(t.TempDir(), filepath.Base(dars[len(dars)-1]))
	s.mustDC(time.Minute, "cp", "splice:"+dars[len(dars)-1], local)
	return local
}

func darVersionLess(a, b string) bool {
	va, vb := darVersion(a), darVersion(b)
	for i := range min(len(va), len(vb)) {
		if va[i] != vb[i] {
			return va[i] < vb[i]
		}
	}
	return len(va) < len(vb)
}

func darVersion(path string) []int {
	base := strings.TrimSuffix(filepath.Base(path), ".dar")
	var out []int
	for _, part := range strings.Split(base[strings.LastIndex(base, "-")+1:], ".") {
		n, _ := strconv.Atoi(part)
		out = append(out, n)
	}
	return out
}

func uploadDefault(t *testing.T, instance, participant, path string) {
	t.Helper()
	cmd := dar.Build(false)
	cmd.SetOut(logWriter{t})
	cmd.SetErr(logWriter{t})
	cmd.SetArgs([]string{"upload", path, "--instance", instance, "--participant", participant})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := cmd.ExecuteContext(ctx); err != nil {
		t.Fatalf("dar upload: %v", err)
	}
}

func TestMultiSyncUpstreamProfile(t *testing.T) {
	requireTopologyE2E(t)
	for _, tag := range spliceTags() {
		t.Run(tag, func(t *testing.T) {
			name := "gate-up" + strings.ReplaceAll(tag, ".", "")
			in := newInstance(t, name, tag)
			st := in.mustUp(localnet.UpOptions{Version: tag, Profiles: []string{localnet.MultiSyncProfileName}})
			if st.Status != registry.StatusRunning || !slices.Contains(st.Profiles, localnet.MultiSyncProfileName) {
				t.Fatalf("status %s, profiles %v", st.Status, st.Profiles)
			}
			if err := in.s.exited0(multiSyncReady); err != nil {
				t.Fatal(err)
			}
			requireConnectivity(t, in.s, st, map[string][]string{
				"app-provider": {"global", appSyncAlias},
				"app-user":     {"global", appSyncAlias},
			})

			path := newestDAR(t, in.s, "splitwell")
			info, err := cdkdar.Open(path)
			if err != nil || info.MainPackage() == nil {
				t.Fatalf("read %s: %v", path, err)
			}
			main := info.MainPackage().PackageID
			uploadDefault(t, name, "app-provider", path)

			vetted := map[string]bool{}
			waitUntil(t, 3*time.Minute, 5*time.Second, filepath.Base(path)+" vetted on both synchronizers", func() error {
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				matrix, err := darops.VettingMatrix(ctx, darops.Dialers{Admin: darops.DialPackageAdmin, Ledger: darops.DialLedger},
					darops.MatrixRequest{State: in.state(), MainIDs: []string{main}})
				if err != nil {
					return err
				}
				clear(vetted)
				for _, row := range matrix[main] {
					if row.Participant == "app-provider" {
						vetted[row.Synchronizer] = row.Vetted
					}
				}
				if !vetted["global"] || !vetted[appSyncAlias] {
					return fmt.Errorf("main package %s on app-provider: %v", main, vetted)
				}
				return nil
			})
			t.Logf("dar upload with no --synchronizer vetted %s on %v", filepath.Base(path), vetted)
			settle(t)
		})
	}
}
