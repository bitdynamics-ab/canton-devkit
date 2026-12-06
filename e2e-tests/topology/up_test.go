package topology

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology/render"
)

const upLab = `version: 1
spliceVersion: %s
dedicatedSynchronizers:
  settlement: {}
validators:
  - name: alpha
    synchronizers:
      - name: settlement
  - name: beta
`

type logWriter struct{ t *testing.T }

func (w logWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

func progressFor(t *testing.T) localnet.Progress {
	return &localnet.TextProgress{OutW: logWriter{t}, ErrW: logWriter{t}}
}

func removeProject(project string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	_ = exec.CommandContext(ctx, "docker", "compose", "-p", project, "down", "-v", "--remove-orphans", "--timeout", "20").Run()
}

func stackFor(t *testing.T, name, tag string) (*stack, *registry.State, error) {
	st, err := registry.Read(name)
	if err != nil {
		return nil, nil, fmt.Errorf("read instance %s: %w", name, err)
	}
	if len(st.ComposeFiles) == 0 {
		return nil, nil, fmt.Errorf("instance %s has no compose files yet", name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	v, err := resolveTag(ctx, tag)
	if err != nil {
		return nil, nil, err
	}
	adapter, err := adapterForMajor(v.Major)
	if err != nil {
		return nil, nil, err
	}
	var envFiles []string
	for _, f := range adapter.EnvFiles() {
		envFiles = append(envFiles, filepath.Join(st.ProjectDir, f))
	}
	envFiles = append(envFiles, filepath.Join(st.DataDir, "overlay.env"))
	s := &stack{
		t: t, spec: stackSpec{Name: name, Tag: tag, Profiles: st.Profiles}, major: v.Major, tree: st.ProjectDir,
		dir: st.DataDir, project: st.ComposeProject, files: st.ComposeFiles, envFiles: envFiles, env: os.Environ(),
	}
	return s, st, nil
}

type instance struct {
	t    *testing.T
	name string
	tag  string
	mem  *memSampler
	s    *stack
}

func newInstance(t *testing.T, name, tag string) *instance {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	project := "canton-" + name
	removeProject(project)
	in := &instance{t: t, name: name, tag: tag, mem: startMemSampler(name + "-")}
	t.Cleanup(func() {
		if in.s != nil {
			in.s.cleanup()
			return
		}
		removeProject(project)
	})
	return in
}

func topologyUp(name, yaml string) localnet.UpOptions {
	return localnet.UpOptions{Topology: &localnet.TopologyInput{YAML: []byte(yaml), Source: "e2e:" + name}}
}

func lifecycleContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 40*time.Minute)
}

func (in *instance) up(opts localnet.UpOptions) int {
	in.t.Helper()
	opts.Name, opts.AllowUncurated = in.name, true
	ctx, cancel := lifecycleContext()
	defer cancel()
	start := time.Now()
	code := localnet.RunUp(ctx, progressFor(in.t), &opts)
	in.t.Logf("up exited %d after %s", code, time.Since(start).Round(time.Second))
	if in.s == nil {
		if s, _, err := stackFor(in.t, in.name, in.tag); err == nil {
			s.mem = in.mem
			in.s = s
			in.t.Cleanup(s.recordResults)
		}
	}
	return code
}

func (in *instance) failingUp(opts localnet.UpOptions) (*failedStep, int) {
	in.t.Helper()
	opts.Name, opts.AllowUncurated = in.name, true
	ctx, cancel := lifecycleContext()
	defer cancel()
	rec := &failedStep{Progress: progressFor(in.t)}
	return rec, localnet.RunUp(ctx, rec, &opts)
}

func (in *instance) retarget(tag string) {
	in.t.Helper()
	s, _, err := stackFor(in.t, in.name, tag)
	if err != nil {
		in.t.Fatal(err)
	}
	s.mem = in.mem
	in.tag, in.s = tag, s
}

func (in *instance) mustUp(opts localnet.UpOptions) *registry.State {
	in.t.Helper()
	if code := in.up(opts); code != localnet.ExitSuccess {
		in.t.Fatalf("up exited %d", code)
	}
	return in.state()
}

func (in *instance) restart() int {
	ctx, cancel := lifecycleContext()
	defer cancel()
	return localnet.RunRestart(ctx, logWriter{in.t}, logWriter{in.t}, &localnet.RestartOptions{Name: in.name})
}

func (in *instance) downAndStart() {
	in.t.Helper()
	in.down()
	ctx, cancel := lifecycleContext()
	defer cancel()
	if code := localnet.RunStart(ctx, progressFor(in.t), logWriter{in.t}, logWriter{in.t}, &localnet.StartOptions{Name: in.name}); code != localnet.ExitSuccess {
		in.t.Fatalf("start after down exited %d", code)
	}
}

func (in *instance) down() {
	in.t.Helper()
	ctx, cancel := lifecycleContext()
	defer cancel()
	if code := localnet.RunDown(ctx, logWriter{in.t}, logWriter{in.t}, &localnet.DownOptions{Name: in.name}); code != localnet.ExitSuccess {
		in.t.Fatalf("down exited %d", code)
	}
}

func (in *instance) state() *registry.State {
	in.t.Helper()
	st, err := registry.Read(in.name)
	if err != nil {
		in.t.Fatal(err)
	}
	return st
}

func savedPlan(t *testing.T, st *registry.State) *types.TopologyPlan {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(st.DataDir, render.DirName, localnet.TopologyPlanFile))
	if err != nil {
		t.Fatalf("saved plan: %v", err)
	}
	var saved struct {
		Plan *types.TopologyPlan `json:"plan"`
	}
	if err := json.Unmarshal(data, &saved); err != nil || saved.Plan == nil {
		t.Fatalf("decode saved plan: %v", err)
	}
	return saved.Plan
}

func dialCaptured(t *testing.T, st *registry.State, node, token string) *ledger.Client {
	t.Helper()
	port := st.Ports[registry.ParticipantPortKey(registry.PortLedger, node)]
	if port == 0 {
		t.Fatalf("no captured ledger port for %s: %v", node, st.Ports)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := ledger.Dial(ctx, ledger.DialOptions{Endpoint: "127.0.0.1:" + strconv.Itoa(port), PlainText: true, Token: ledger.StaticToken(token)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func participantID(c *ledger.Client) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := c.GetParticipantId(ctx)
	if err != nil {
		return "", err
	}
	return resp.GetParticipantId(), nil
}

func requireUpstreamRolesOff(t *testing.T, s *stack, st *registry.State) {
	t.Helper()
	if got := st.Topology.ParticipantNames(); !slices.Equal(got, []string{"sv", "alpha", "beta"}) {
		t.Errorf("participants = %v", got)
	}
	if slices.Contains(st.Profiles, "app-provider") || slices.Contains(st.Profiles, "app-user") {
		t.Errorf("profiles = %v", st.Profiles)
	}
	for _, svc := range s.services() {
		if strings.HasSuffix(svc, "-app-provider") || strings.HasSuffix(svc, "-app-user") {
			t.Errorf("service %s is active with its role off", svc)
		}
	}
	for _, prefix := range []int{2, 3} {
		if err := s.participantReady(prefix*1000+900, prefix*1000+961); err == nil {
			t.Errorf("upstream participant %dxxx is serving with its role off", prefix)
		}
	}
}

func requireGeneratedNodes(t *testing.T, s *stack, st *registry.State, plan *types.TopologyPlan) {
	t.Helper()
	for _, n := range plan.Nodes {
		if n.Origin != topology.OriginGenerated {
			continue
		}
		name := n.Name
		waitUntil(t, 5*time.Minute, 5*time.Second, name+" participant ready", func() error {
			return s.participantReady(n.Ports.HTTPHealth, n.Ports.GRPCHealth)
		})
		waitUntil(t, 15*time.Minute, 10*time.Second, name+" validator ready", func() error {
			return s.validatorReady(n.Ports.ValidatorAdmin)
		})
		for _, db := range n.Databases {
			if err := s.databaseExists(db); err != nil {
				t.Error(err)
			}
		}
		cred, ok := st.Credentials[name]
		if !ok {
			t.Fatalf("no captured credential for %s", name)
		}
		pid, err := participantID(dialCaptured(t, st, name, cred.JWT))
		if err != nil {
			t.Fatalf("%s rejected its captured HS256 token: %v", name, err)
		}
		t.Logf("%s: participant %s on host port %d", name, pid, st.Ports[registry.ParticipantPortKey(registry.PortLedger, name)])
		wrong, err := splice.SignToken(splice.CredentialInputs{Participant: name, User: cred.User, Audience: "https://wrong-audience.invalid"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := participantID(dialCaptured(t, st, name, wrong)); err == nil {
			t.Errorf("%s accepted a token for the wrong audience", name)
		}
	}
	for _, sync := range plan.Synchronizers {
		for _, db := range sync.Databases {
			if err := s.databaseExists(db); err != nil {
				t.Error(err)
			}
		}
	}
}

func requireConnectivity(t *testing.T, s *stack, st *registry.State, want map[string][]string) map[string]map[string]string {
	t.Helper()
	if err := s.exited0("multi-sync-startup"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	ids := map[string]map[string]string{}
	for node, aliases := range want {
		c := dialCaptured(t, st, node, st.Credentials[node].JWT)
		var party string
		waitUntil(t, 5*time.Minute, 5*time.Second, node+" operator party", func() error {
			p, err := localPartyWithPrefix(c, strings.ReplaceAll(node, "-", "_")+"_")
			party = p
			return err
		})
		waitUntil(t, 5*time.Minute, 5*time.Second, node+" connections", func() error {
			got, err := connectedAliases(c, party)
			if err != nil {
				return err
			}
			if err := requireAliases(got, aliases...); err != nil {
				return err
			}
			if len(got) != len(aliases) {
				return fmt.Errorf("%s is connected to %v, want only %v", node, got, aliases)
			}
			ids[node] = got
			return nil
		})
		t.Logf("%s connected: %v", node, ids[node])
	}
	return ids
}

func TestUpTopologyGates(t *testing.T) {
	requireTopologyE2E(t)
	for _, tag := range spliceTags() {
		t.Run(tag, func(t *testing.T) {
			name := "topo-up" + strings.ReplaceAll(tag, ".", "")
			in := newInstance(t, name, tag)
			st := in.mustUp(topologyUp(name, fmt.Sprintf(upLab, tag)))
			plan := savedPlan(t, st)
			if st.Topology.Digest != plan.Digest || st.Status != registry.StatusRunning {
				t.Fatalf("instance %s: status %s, topology digest %s, saved plan %s", name, st.Status, st.Topology.Digest, plan.Digest)
			}

			requireUpstreamRolesOff(t, in.s, st)
			requireGeneratedNodes(t, in.s, st, plan)
			matrix := map[string][]string{"alpha": {"global", "settlement"}, "beta": {"global"}}
			ids := requireConnectivity(t, in.s, st, matrix)

			in.downAndStart()
			again := in.state()
			if again.Topology.Digest != plan.Digest || savedPlan(t, again).Digest != plan.Digest {
				t.Fatalf("replay changed the topology: %s, saved %s, want %s", again.Topology.Digest, savedPlan(t, again).Digest, plan.Digest)
			}
			if !slices.Contains(again.ComposeFiles, filepath.Join(again.DataDir, render.DirName, render.ComposeFile)) {
				t.Fatalf("replay dropped the topology overlay: %v", again.ComposeFiles)
			}
			requireGeneratedNodes(t, in.s, again, plan)
			after := requireConnectivity(t, in.s, again, matrix)
			for node, aliases := range ids {
				for alias, id := range aliases {
					if after[node][alias] != id {
						t.Errorf("%s: %s id changed across down and start: %s → %s", node, alias, id, after[node][alias])
					}
				}
			}
			t.Logf("down and start replayed the saved topology with the same synchronizer ids")
			settle(t)
		})
	}
}
