package topology

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology/render"
)

const renderLab = `dedicatedSynchronizers:
  app-synchronizer: {}
  settlement: {}
validators:
  - name: app-provider
    synchronizers: [{name: app-synchronizer}, {name: settlement}]
  - name: trader
    synchronizers: [{name: settlement, priority: 1}, {name: app-synchronizer}]
`

func projectName(name, tag string) string {
	return "topo-" + name + "-" + strings.ReplaceAll(tag, ".", "")
}

func upstreamTree(t *testing.T, tag string) (string, splice.Version) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	v, err := resolveTag(ctx, tag)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := splice.Fetch(ctx, v, splice.CacheRoot(), io.Discard)
	if err != nil {
		t.Fatalf("fetch Splice %s: %v", tag, err)
	}
	return tree, v
}

func readUpstream(t *testing.T, tree string, rel ...string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(append([]string{tree}, rel...)...))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func labPlan(t *testing.T, instance, tag, src string) *types.TopologyPlan {
	t.Helper()
	f, issues := topology.Parse([]byte("version: 1\nname: " + instance + "\nspliceVersion: " + tag + "\n" + src))
	if f == nil || topology.HasErrors(issues) {
		t.Fatalf("parse: %v", issues)
	}
	if issues := topology.Validate(f, topology.ValidateEnv{}); topology.HasErrors(issues) {
		t.Fatalf("validate: %v", issues)
	}
	plan, issues := topology.NewPlan(f, topology.PlanInput{})
	if topology.HasErrors(issues) {
		t.Fatalf("plan: %v", issues)
	}
	return plan
}

func materialize(t *testing.T, tree, dataDir string, plan *types.TopologyPlan) *render.Output {
	t.Helper()
	out, err := render.Materialize(render.Input{
		Plan:    plan,
		DataDir: dataDir,
		Upstream: render.Upstream{
			AlphaEnv:  readUpstream(t, tree, "env", "alpha-protocol-version.env"),
			Resources: readUpstream(t, tree, "resource-constraints.yaml"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func hoconKeys(conf string) map[string]bool {
	keys := map[string]bool{}
	var stack []string
	for _, raw := range strings.Split(conf, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case line == "", strings.HasPrefix(line, "#"), strings.HasPrefix(line, "//"),
			strings.HasPrefix(line, "include"), strings.HasPrefix(line, "{"), strings.HasPrefix(line, "]"):
			continue
		case strings.HasPrefix(line, "}"):
			stack = stack[:len(stack)-1]
			continue
		}
		end := strings.IndexAny(line, " ={:")
		if end < 0 {
			end = len(line)
		}
		key := line[:end]
		if strings.HasSuffix(line, "{") {
			stack = append(stack, key)
			continue
		}
		keys[strings.Join(append(slices.Clone(stack), key), ".")] = true
	}
	return keys
}

func block(keys map[string]bool, root string) []string {
	var out []string
	for k := range keys {
		if rel, ok := strings.CutPrefix(k, root+"."); ok {
			out = append(out, rel)
		}
	}
	slices.Sort(out)
	return out
}

func merged(files ...[]byte) map[string]bool {
	var b strings.Builder
	for _, f := range files {
		b.Write(f)
		b.WriteString("\n")
	}
	return hoconKeys(b.String())
}

func renderedFile(t *testing.T, out *render.Output, rel string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(out.Dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func requireSameKeys(t *testing.T, what string, got, upstream, additions []string) {
	t.Helper()
	if len(upstream) == 0 {
		t.Errorf("%s: found no upstream keys to compare with", what)
	}
	want := slices.Clone(upstream)
	want = append(want, additions...)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s keys differ from upstream\n got:  %v\n want: %v", what, got, want)
	}
}

func TestRenderedBlocksMatchUpstream(t *testing.T) {
	requireTopologyE2E(t)
	for _, tag := range spliceTags() {
		t.Run(tag, func(t *testing.T) {
			tree, v := upstreamTree(t, tag)
			shape, err := render.ShapeFor(v.Major)
			if err != nil {
				t.Fatal(err)
			}
			out := materialize(t, tree, t.TempDir(), labPlan(t, "lab", tag, renderLab))
			conf := func(rel ...string) []byte { return readUpstream(t, tree, append([]string{"conf"}, rel...)...) }

			upCanton := merged(conf("canton", "app-provider", "app.conf"), conf("canton", "app-provider", "app-auth.conf"))
			gotCanton := hoconKeys(string(renderedFile(t, out, render.CantonConf)))
			requireSameKeys(t, "participant", block(gotCanton, "canton.participants.trader"),
				block(upCanton, "canton.participants.app-provider"), []string{"storage.parameters.max-connections"})
			requireSameKeys(t, "sequencer", block(gotCanton, "canton.sequencers.settlement-sequencer"),
				block(upCanton, "canton.sequencers.app-sequencer"),
				[]string{"storage.parameters.max-connections", "sequencer.config.storage.parameters.max-connections"})
			requireSameKeys(t, "mediator", block(gotCanton, "canton.mediators.settlement-mediator"),
				block(upCanton, "canton.mediators.app-mediator"), []string{"storage.parameters.max-connections"})

			upSplice := merged(conf("splice", "app-provider", "app.conf"), conf("splice", "app-provider", "app-auth.conf"))
			gotSplice := hoconKeys(string(renderedFile(t, out, render.SpliceConf)))
			requireSameKeys(t, "validator", block(gotSplice, "canton.validator-apps.trader-validator_backend"),
				block(upSplice, "canton.validator-apps.app-provider-validator_backend"), nil)

			upConsole := merged(conf("console", "app-provider", "app.conf"), conf("console", "app-provider", "app-auth.conf"))
			gotConsole := hoconKeys(string(renderedFile(t, out, render.ConsoleConf)))
			for _, pair := range [][2]string{
				{"remote-participants.trader", "remote-participants.app-provider"},
				{"remote-sequencers.settlement-sequencer", "remote-sequencers.app-sequencer"},
				{"remote-mediators.settlement-mediator", "remote-mediators.app-mediator"},
			} {
				requireSameKeys(t, "console "+pair[0], block(gotConsole, "canton."+pair[0]), block(upConsole, "canton."+pair[1]), nil)
			}

			health := string(readUpstream(t, tree, "docker", "canton", "health-check.sh"))
			if strings.Contains(health, "/health/ready") != shape.CantonHealthHTTP {
				t.Errorf("Splice %s probes canton health over HTTP=%v, the %s shape says %v", tag, strings.Contains(health, "/health/ready"), shape.Major, shape.CantonHealthHTTP)
			}
			if !strings.Contains(string(readUpstream(t, tree, "docker", "splice", "health-check.sh")), "/api/validator/readyz") {
				t.Errorf("Splice %s no longer probes validators at /api/validator/readyz", tag)
			}
			for _, role := range []string{"app-provider", "app-user"} {
				env := string(readUpstream(t, tree, "env", role+"-auth-on.env"))
				seg := strings.ToUpper(strings.ReplaceAll(role, "-", "_"))
				if !strings.Contains(env, "AUTH_"+seg+"_VALIDATOR_USER_NAME="+render.LedgerUser+"\n") || !strings.Contains(env, render.Audience) {
					t.Errorf("Splice %s %s auth defaults changed:\n%s", tag, role, env)
				}
			}
			for _, want := range []string{"generate_jwt()", "/app/pre-startup/on/*.sh", "/app/app-synchronizer.sc", "$AUTH_APP_USER_VALIDATOR_USER_NAME"} {
				if !strings.Contains(string(readUpstream(t, tree, "docker", "console", "entrypoint.sh")), want) {
					t.Errorf("Splice %s console entrypoint lacks %q", tag, want)
				}
			}
		})
	}
}

type composeService struct {
	Environment map[string]*string `json:"environment"`
	Volumes     []struct {
		Source   string `json:"source"`
		Target   string `json:"target"`
		ReadOnly bool   `json:"read_only"`
	} `json:"volumes"`
	Healthcheck *struct {
		Test []string `json:"test"`
	} `json:"healthcheck"`
	MemLimit any `json:"mem_limit"`
}

func (c composeService) source(target string) string {
	for _, v := range c.Volumes {
		if v.Target == target {
			return v.Source
		}
	}
	return ""
}

func (c composeService) env(key string) string {
	if v := c.Environment[key]; v != nil {
		return *v
	}
	return ""
}

func renderedStack(t *testing.T, name, tag, src string) (*stack, *render.Output, *types.TopologyPlan) {
	t.Helper()
	tree, _ := upstreamTree(t, tag)
	instance := projectName(name, tag)
	plan := labPlan(t, instance, tag, src)
	dataDir := t.TempDir()
	out := materialize(t, tree, dataDir, plan)
	participants := render.Participants(plan)
	vhosts, err := localnet.WriteNginxVhostOverlay(dataDir, instance, participants, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	s := newStack(t, stackSpec{
		Name:         name,
		Tag:          tag,
		Profiles:     out.Profiles,
		Env:          out.OverlayEnv,
		Overlays:     []string{vhosts, out.ComposeFile},
		Participants: participants,
	})
	return s, out, plan
}

func TestRenderedOverlayMergesIntoUpstreamCompose(t *testing.T) {
	requireTopologyE2E(t)
	for _, tag := range spliceTags() {
		t.Run(tag, func(t *testing.T) {
			s, out, _ := renderedStack(t, "rcfg", tag, renderLab)
			var cfg struct {
				Services map[string]composeService `json:"services"`
			}
			if err := json.Unmarshal(s.mustDC(time.Minute, "config", "--format", "json"), &cfg); err != nil {
				t.Fatal(err)
			}
			if _, ok := cfg.Services["wallet-web-ui-app-user"]; ok {
				t.Error("app-user services are active with the role off")
			}
			canton, spl, nginx, startup, pg := cfg.Services["canton"], cfg.Services["splice"], cfg.Services["nginx"], cfg.Services["multi-sync-startup"], cfg.Services["postgres"]
			health := []string{"CMD", "bash", "/app/devkit/health-check.sh"}
			for name, c := range map[string]composeService{"canton": canton, "splice": spl} {
				if c.source("/app/devkit") != filepath.Join(out.Dir, name) || !strings.Contains(c.env("ADDITIONAL_CONFIG_DEVKIT_TOPOLOGY"), "/app/devkit/topology.conf") {
					t.Errorf("%s: devkit mount %q, include %q", name, c.source("/app/devkit"), c.env("ADDITIONAL_CONFIG_DEVKIT_TOPOLOGY"))
				}
				if c.Healthcheck == nil || !slices.Equal(c.Healthcheck.Test, health) {
					t.Errorf("%s healthcheck = %+v", name, c.Healthcheck)
				}
				if c.source("/app/health-check.sh") == "" {
					t.Errorf("%s lost the upstream health check the wrapper calls", name)
				}
			}
			if spl.env("DEVKIT_TRADER_ONBOARDING_SECRET") != "trader-validator-onboarding-secret" || !strings.HasPrefix(spl.env("DEVKIT_TRADER_PARTY_HINT"), "trader_") {
				t.Errorf("splice env = %v", spl.Environment)
			}
			if fmt.Sprint(canton.MemLimit) != strconv.Itoa((4096+512)<<20) || !strings.Contains(canton.env("_JAVA_OPTIONS"), "-Xmx2944m") {
				t.Errorf("canton limit %v, java options %q", canton.MemLimit, canton.env("_JAVA_OPTIONS"))
			}
			for _, db := range []string{"PARTICIPANT_TRADER", "VALIDATOR_TRADER", "SEQUENCER_SETTLEMENT", "MEDIATOR_SETTLEMENT"} {
				if pg.env("CREATE_DATABASE_DEVKIT_"+db) == "" {
					t.Errorf("postgres lacks CREATE_DATABASE_DEVKIT_%s", db)
				}
			}
			if nginx.source("/etc/nginx/templates/devkit-validators.conf.template") != filepath.Join(out.Dir, render.NginxConf) || nginx.source("/etc/nginx/includes") == "" {
				t.Errorf("nginx volumes = %+v", nginx.Volumes)
			}
			for target, want := range map[string]string{
				"/app/app.conf":                        filepath.Join(out.Dir, render.ConsoleConf),
				"/app/app-synchronizer.sc":             filepath.Join(out.Dir, render.ConsoleScript),
				"/app/pre-startup/on/devkit-tokens.sh": filepath.Join(out.Dir, render.ConsoleTokens),
				"/app/devkit/upstream-console.conf":    filepath.Join(s.tree, "conf", "console", "app.conf"),
			} {
				if got := startup.source(target); got != want {
					t.Errorf("multi-sync-startup %s from %q, want %q", target, got, want)
				}
			}
			if _, ok := startup.Environment["CANTON_PROTOCOL_VERSION"]; !ok || startup.env("AUTH_APP_USER_VALIDATOR_USER_NAME") != render.LedgerUser || startup.env("AUTH_APP_USER_AUDIENCE") != render.Audience {
				t.Errorf("multi-sync-startup env = %v", startup.Environment)
			}
		})
	}
}

const verifyScript = `require(%[1]s.synchronizers.config("settlement").exists(_.priority == %[2]d), "trader settlement priority")
require(%[1]s.synchronizers.config("app-synchronizer").exists(_.priority == 0), "trader app-synchronizer priority")
require(%[3]s.synchronizers.config("settlement").exists(_.priority == 0), "app-provider settlement priority")
val devkitVerifyFlag = SynchronizerTrustCertificate.ParticipantTopologyFeatureFlag.EnableMultiSynchronizer
Seq(%[1]s, %[3]s).foreach { participant =>
  val ids = participant.synchronizers.list_connected().map(_.synchronizerId).distinct
  require(ids.size == 3, s"${participant.name} is connected to ${ids.size} synchronizers")
  ids.foreach { id =>
    require(
      participant.topology.synchronizer_trust_certificates
        .list(store = Some(TopologyStoreId.Synchronizer(id)), filterUid = participant.id.filterString)
        .exists(_.item.featureFlags.contains(devkitVerifyFlag)),
      s"${participant.name} lacks the multi-synchronizer flag on $id",
    )
  }
}
println("devkit-verify: ok")
`

func verifyConsole(t *testing.T, s *stack, priority int) {
	t.Helper()
	path := filepath.Join(s.dir, "verify.sc")
	if err := os.WriteFile(path, []byte(fmt.Sprintf(verifyScript, "`trader`", priority, "`app-provider`")), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := s.dc(10*time.Minute, "run", "--rm", "--no-deps", "-T", "-v", path+":/app/verify.sc:ro", "--entrypoint", "/bin/bash", multiSyncStartup,
		"-c", "sed 's#/app/app-synchronizer.sc#/app/verify.sc#' /app/entrypoint.sh > /tmp/verify-entrypoint.sh && bash /tmp/verify-entrypoint.sh")
	if err != nil || !strings.Contains(string(out), "devkit-verify: ok") {
		t.Fatalf("console verification: %v\n%s", err, tail(out, 40))
	}
}

func rerunBootstrap(t *testing.T, s *stack, what string) {
	t.Helper()
	s.mustDC(5*time.Minute, "up", "-d", "--force-recreate", "--no-deps", multiSyncStartup)
	waitUntil(t, 10*time.Minute, 5*time.Second, what, func() error {
		st, err := s.state(multiSyncStartup)
		if err != nil {
			return err
		}
		if st.Status != "exited" {
			return fmt.Errorf("status=%s", st.Status)
		}
		if st.ExitCode != "0" {
			logs, _ := s.dc(time.Minute, "logs", "--no-color", "--tail", "60", multiSyncStartup)
			t.Fatalf("generated bootstrap exited %s:\n%s", st.ExitCode, tail(logs, 60))
		}
		return nil
	})
}

func TestRenderedTopologyBootsOnLocalNet(t *testing.T) {
	requireTopologyE2E(t)
	for _, tag := range spliceTags() {
		t.Run(tag, func(t *testing.T) {
			s, out, plan := renderedStack(t, "rlab", tag, renderLab)
			startPhaseOne(t, s)
			t.Logf("phase 2 up returned after %s", startPhaseTwo(s).Round(time.Second))
			waitBootstrapDone(t, s, 15*time.Minute)

			trader := plan.Nodes[2]
			for _, db := range trader.Databases {
				if err := s.databaseExists(db); err != nil {
					t.Error(err)
				}
			}
			ids := map[string]map[string]string{}
			for _, p := range []struct {
				name, prefix string
				port         int
			}{{"app-provider", "app_provider_", 3901}, {"trader", "trader_", trader.Ports.Ledger}} {
				c := s.ledgerClient(p.port)
				party, err := localPartyWithPrefix(c, p.prefix)
				if err != nil {
					t.Fatalf("%s operator party: %v", p.name, err)
				}
				got, err := connectedAliases(c, party)
				if err != nil {
					t.Fatal(err)
				}
				if err := requireAliases(got, "global", "app-synchronizer", "settlement"); err != nil {
					t.Fatalf("%s: %v", p.name, err)
				}
				ids[p.name] = got
				t.Logf("%s connected: %v", p.name, got)
			}
			verifyConsole(t, s, 1)

			rerunBootstrap(t, s, "bootstrap re-run exited 0")
			c := s.ledgerClient(trader.Ports.Ledger)
			party, _ := localPartyWithPrefix(c, "trader_")
			after, err := connectedAliases(c, party)
			if err != nil {
				t.Fatal(err)
			}
			for alias, id := range ids["trader"] {
				if after[alias] != id {
					t.Errorf("%s id changed across the bootstrap re-run: %s → %s", alias, id, after[alias])
				}
			}

			changed := labPlan(t, plan.Instance, tag, strings.Replace(renderLab, "priority: 1", "priority: 3", 1))
			if got := materialize(t, s.tree, filepath.Dir(out.Dir), changed); got.ComposeFile != out.ComposeFile {
				t.Fatalf("re-render moved the overlay: %s", got.ComposeFile)
			}
			rerunBootstrap(t, s, "bootstrap after a priority change exited 0")
			verifyConsole(t, s, 3)
			t.Logf("priority change applied by re-running the generated bootstrap")

			settle(t)
		})
	}
}
