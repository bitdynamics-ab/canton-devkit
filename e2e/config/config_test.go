package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

const (
	name          = "e2e-config"
	builtinName   = "e2e-multi-sync"
	settlement    = "settlement"
	readyTimeout  = 5 * time.Minute
	settle        = time.Minute
	exitUserError = 1
	exitCheck     = 5
)

var oneShots = []string{"multi-sync-startup", "multi-sync-ready"}

const header = `version: 1
name: ` + name + `
spliceVersion: %s
dedicatedSynchronizers:
  settlement:
`

const firstFile = header + `validators:
  - name: bank
    synchronizers:
      - name: settlement
        priority: 10
    parties:
      - hint: alice
        amulets: "1000"
    users:
      - id: alice-app
        primaryParty: alice
        rights: [CanReadAs]
  - name: exchange
    synchronizers:
      - name: settlement
    parties:
      - hint: bob
    users:
      - id: bob-app
        primaryParty: bob
`

const changedFile = header + `validators:
  - name: bank
    synchronizers:
      - name: settlement
        priority: 10
    parties:
      - hint: alice
        amulets: "1000"
    users:
      - id: alice-app
        primaryParty: alice
        rights: [CanReadAs]
  - name: exchange
    synchronizers:
      - name: settlement
    parties:
      - hint: bob
        amulets: "250"
      - hint: carol
    users:
      - id: bob-app
        primaryParty: bob
      - id: carol-app
        primaryParty: carol
packages:
  - project: .
  - dar: %s
    uploadTo: [bank, exchange]
    vet:
      settlement: [bank, exchange]
      global: [exchange]
`

const anotherValidator = `  - name: broker
`

type journey struct {
	*harness.Harness
	web      *harness.Web
	app      project
	external project
	localnet harness.Project
	ledgers  map[string]harness.Ledger
}

type owner struct{ validator, party, user string }

var (
	alice = owner{"bank", "alice", "alice-app"}
	bob   = owner{"exchange", "bob", "bob-app"}
	carol = owner{"exchange", "carol", "carol-app"}
)

type check struct {
	Kind      string `json:"kind"`
	Validator string `json:"validator"`
	Name      string `json:"name"`
	Status    string `json:"status"`
}

type report struct {
	OK     bool    `json:"ok"`
	Checks []check `json:"checks"`
}

type planReport struct {
	Valid bool `json:"valid"`
	Plan  struct {
		Digest   string `json:"digest"`
		Packages []struct {
			Name     string   `json:"name"`
			UploadTo []string `json:"upload_to"`
		} `json:"packages"`
	} `json:"plan"`
}

func TestConfigFile(t *testing.T) {
	h := harness.New(t, "config")
	j := &journey{Harness: h, localnet: h.Project("canton-" + name)}
	j.selectVersion()
	j.app = newProject(h, projectPackage, fmt.Sprintf(devkitComponent, h.DPMComponent()))
	j.external = newProject(h, externalPackage, "")
	j.DPM(j.external.dir, "build")
	j.web = j.StartWeb()
	file := j.app.write("localnet.yaml", fmt.Sprintf(firstFile, j.Version))

	j.Step("both surfaces write, describe and check a file", j.offline)

	j.Cleanup(func() {
		if j.Failed() {
			j.localnet.SaveLogs()
		}
		j.remove(name, j.localnet)
	})
	var balance *big.Rat
	j.Step("dpm localnet up -f starts the LocalNet and creates what the file declares", func() {
		up := j.DPM(j.app.dir, "localnet", "up", "-f", "localnet.yaml")
		j.localnet.RequireHealthy(readyTimeout, oneShots...)
		j.connect()
		for _, o := range []owner{alice, bob} {
			j.requireSynchronizers(o)
			j.requireVetted(j.app, o, "global", settlement)
		}
		j.requireRights(alice, "CanActAs", "CanReadAs")
		j.requireRights(bob, "CanActAs")
		j.requirePreferred(alice, settlement)
		balance = j.requireBalance(alice, 1000)
		j.requireChecks()
		up.Verified("-f creates the validators, synchronizers, priority, parties, users, balance and project package on the ledger")
	})

	j.Step("--validator selects a validator from the file", func() {
		_, party, err := j.as(bob)
		j.Must(err)
		contracts := j.CLI("localnet", "contracts", "ls", "--name", name, "--validator", "exchange", "--party", party, "--format", "json")
		if !strings.Contains(contracts.Stdout, j.app.packageID()) || !strings.Contains(contracts.Stdout, party) {
			j.Fatalf("contracts ls on exchange lacks the contracts of bob\n%s", contracts.Stdout)
		}
		contracts.Verified("--validator reads a validator that a config file declares")
	})

	j.Step("config verify finds a package that is no longer vetted, and up repairs it", func() {
		exchange := j.ledgers["exchange"]
		connected, err := exchange.Synchronizers("")
		j.Must(err)
		j.Must(exchange.Unvet(connected["global"], j.app.packageID()))
		j.requireNotVetted(j.app, bob, "global")
		j.requireChecks("fail vetting exchange " + projectPackage + " on global")
		j.CLI("localnet", "down", name)
		up := j.CLI("localnet", "up", name)
		j.localnet.RequireHealthy(readyTimeout, oneShots...)
		j.connect()
		j.requireVetted(j.app, bob, "global", settlement)
		if again := j.requireBalance(alice, 1000); again.Cmp(new(big.Rat).Add(balance, big.NewRat(500, 1))) > 0 {
			j.Fatalf("alice was funded twice: %s, then %s", balance.FloatString(2), again.FloatString(2))
		}
		j.requireChecks()
		up.Verified("without -f creates again only what is missing")
	})

	dar, err := filepath.Rel(j.app.dir, j.external.dar())
	j.Must(err)
	changed := fmt.Sprintf(changedFile, j.Version, dar)
	j.Step("up -f applies what was added to the file", func() {
		j.app.write("localnet.yaml", changed)
		j.CLI("localnet", "down", name)
		up := j.CLI("localnet", "up", "-f", file)
		j.localnet.RequireHealthy(readyTimeout, oneShots...)
		j.connect()
		j.requireSynchronizers(carol)
		j.requireBalance(bob, 250)
		j.requireVetted(j.external, alice, settlement)
		j.requireNotVetted(j.external, alice, "global")
		j.requireVetted(j.external, bob, "global", settlement)
		j.requireVetted(j.app, carol, "global", settlement)
		j.requireChecks()
		up.Verified("-f adds a party, a user, a balance and a DAR vetted per synchronizer")
	})

	j.Step("up -f refuses a change that needs a new network", func() {
		j.CLI("localnet", "down", name)
		more := strings.Replace(changed, "validators:\n", "validators:\n"+anotherValidator, 1)
		up := j.TryCLI("localnet", "up", "-f", j.app.write("more.yaml", more))
		if up.ExitCode != exitUserError || !strings.Contains(up.Stderr, "adds validator broker") {
			j.Fatalf("exit %d, want %d and the change named\n%s", up.ExitCode, exitUserError, up.Stderr)
		}
		if left := j.localnet.Containers(); len(left) != 0 {
			j.Fatalf("a refused file started containers: %v", slices.Collect(maps.Keys(left)))
		}
		up.Verified("-f names a change it cannot apply and starts nothing")
	})

	j.Step("remove deletes the LocalNet", func() {
		j.CLI("localnet", "remove", name, "--force")
		if left := leftovers(j.localnet); left != 0 {
			j.Fatalf("remove left %d Docker resources", left)
		}
	})

	j.Step("the Web UI creates the built-in multi-sync LocalNet", j.builtin)
}

func leftovers(p harness.Project) int {
	return len(p.Containers()) + len(p.Volumes()) + len(p.Networks())
}

func (j *journey) remove(instance string, localnet harness.Project) {
	j.Helper()
	j.Eventually(settle, instance+" is removed", func() error {
		r := j.TryCLI("localnet", "remove", instance, "--force")
		if left := leftovers(localnet); left != 0 || strings.Contains(r.Stderr, "is busy") {
			return fmt.Errorf("exit %d, %d Docker resources left\n%s", r.ExitCode, left, r.Stderr)
		}
		return nil
	})
}

func (j *journey) selectVersion() {
	var versions struct {
		Versions []harness.CatalogueVersion `json:"versions"`
	}
	j.CLI("localnet", "versions", "--offline", "--format", "json").Decode(j.Harness, &versions)
	j.SelectVersion(versions.Versions)
}

func (j *journey) offline() {
	starter := filepath.Join(j.TempDir(), "localnet.yaml")
	written := j.CLI("localnet", "config", "init", "--profile", "multi-sync", "--out", starter)
	j.CLI("localnet", "config", "validate", starter)
	before, err := os.ReadFile(starter)
	j.Must(err)
	refused := j.TryCLI("localnet", "config", "init", "--out", starter)
	after, err := os.ReadFile(starter)
	j.Must(err)
	if refused.ExitCode != exitUserError || !bytes.Equal(before, after) || !bytes.Contains(before, []byte("app-synchronizer")) {
		j.Fatalf("a second config init: exit %d\nbefore:\n%s\nafter:\n%s", refused.ExitCode, before, after)
	}
	written.Verified("writes a valid file and keeps an existing one")

	broken := strings.Replace(fmt.Sprintf(firstFile, j.Version), "- name: settlement\n        priority", "- name: setlement\n        priority", 1)
	type validation struct {
		Valid  bool `json:"valid"`
		Issues []struct {
			Severity string `json:"severity"`
			Path     string `json:"path"`
			Line     int    `json:"line"`
		} `json:"issues"`
	}
	requireMistake := func(got validation) {
		j.Helper()
		line := strings.Count(broken[:strings.Index(broken, "setlement")], "\n") + 1
		for _, issue := range got.Issues {
			if issue.Severity == "error" && issue.Line == line && !got.Valid {
				return
			}
		}
		j.Fatalf("want an error on line %d, got %+v", line, got)
	}
	var viaCLI, viaWeb validation
	cli := j.TryCLI("localnet", "config", "validate", j.app.write("broken.yaml", broken), "--format", "json")
	cli.Decode(j.Harness, &viaCLI)
	requireMistake(viaCLI)
	if cli.ExitCode != exitUserError {
		j.Fatalf("config validate of a broken file: exit %d", cli.ExitCode)
	}
	cli.Verified("reports a mistake on its line")
	web := j.web.Post("/api/config/validate", map[string]string{"yaml": broken})
	web.Decode(j.Harness, &viaWeb)
	requireMistake(viaWeb)
	web.Verified("reports a mistake on its line")

	var planned, planWeb planReport
	plan := j.DPM(j.app.dir, "localnet", "config", "plan", "localnet.yaml", "--format", "json")
	plan.Decode(j.Harness, &planned)
	packages := planned.Plan.Packages
	if len(packages) != 1 || packages[0].Name != projectPackage || !slices.Equal(packages[0].UploadTo, []string{"bank", "exchange"}) {
		j.Fatalf("the plan must upload the project it runs in to both validators: %+v", packages)
	}
	plan.Verified("uses the Daml project that dpm runs in")
	relative := fmt.Sprintf(firstFile, j.Version) + "packages:\n  - project: .\n"
	fromWeb := j.web.Post("/api/config/plan", map[string]string{"yaml": relative, "base_dir": j.app.dir})
	fromWeb.Decode(j.Harness, &planWeb)
	var direct planReport
	j.CLI("localnet", "config", "plan", j.app.write("relative.yaml", relative), "--format", "json").Decode(j.Harness, &direct)
	if !planWeb.Valid || planWeb.Plan.Digest == "" || planWeb.Plan.Digest != direct.Plan.Digest {
		j.Fatalf("plans differ: web %+v, CLI %+v", planWeb, direct)
	}
	fromWeb.Verified("plans the same as the CLI")

	schema, schemaWeb := j.CLI("localnet", "config", "schema"), j.web.Get("/api/config/schema")
	var a, b any
	schema.Decode(j.Harness, &a)
	schemaWeb.Decode(j.Harness, &b)
	first, err := json.Marshal(a)
	j.Must(err)
	second, err := json.Marshal(b)
	j.Must(err)
	if string(first) != string(second) || !strings.Contains(string(first), "dedicatedSynchronizers") {
		j.Fatal("the CLI and the Web UI serve different schemas")
	}
	schema.Verified("same schema as the Web UI")
	schemaWeb.Verified("same schema as the CLI")
}

func (j *journey) connect() {
	j.Helper()
	j.ledgers = j.ledgersOf(name, "bank", "exchange")
}

func (j *journey) ledgersOf(instance string, validators ...string) map[string]harness.Ledger {
	j.Helper()
	var env struct {
		Vars map[string]string `json:"vars"`
	}
	j.CLI("localnet", "env", instance, "--format", "json").Decode(j.Harness, &env)
	ledgers := map[string]harness.Ledger{}
	for _, v := range validators {
		prefix := "CANTON_" + strings.ToUpper(strings.ReplaceAll(v, "-", "_"))
		ledgers[v] = harness.Ledger{URL: env.Vars[prefix+"_JSON_LEDGER_API_URL"], Token: env.Vars[prefix+"_JWT"]}
	}
	return ledgers
}

func (j *journey) as(o owner) (harness.Ledger, string, error) {
	party, err := j.ledgers[o.validator].PartyID(o.party)
	if err != nil {
		return harness.Ledger{}, "", err
	}
	ledger, err := j.ledgers[o.validator].As(o.user)
	return ledger, party, err
}

func (j *journey) requireRights(o owner, kinds ...string) {
	j.Helper()
	_, party, err := j.as(o)
	j.Must(err)
	got, err := j.ledgers[o.validator].Rights(o.user)
	j.Must(err)
	var want []string
	for _, kind := range kinds {
		want = append(want, kind+" "+party)
	}
	if !slices.Equal(got, want) {
		j.Fatalf("%s has the rights %q, want %q", o.user, got, want)
	}
}

func (j *journey) requirePreferred(o owner, alias string) {
	j.Helper()
	ledger, party, err := j.as(o)
	j.Must(err)
	connected, err := j.ledgers[o.validator].Synchronizers(party)
	j.Must(err)
	note := map[string]any{"owner": party, "text": "wherever the priority says"}
	j.Must(ledger.Create(party, j.app.packageID()+":Main:Note", note))
	got, err := ledger.SynchronizerOf(party, note)
	j.Must(err)
	if got == "" || got != connected[alias] {
		j.Fatalf("Canton chose %q for %s, want %s of %v", got, o.party, alias, connected)
	}
}

func (j *journey) requireSynchronizers(o owner) {
	j.Helper()
	_, party, err := j.as(o)
	j.Must(err)
	connected, err := j.ledgers[o.validator].Synchronizers(party)
	j.Must(err)
	if got := slices.Sorted(maps.Keys(connected)); !slices.Equal(got, []string{"global", settlement}) {
		j.Fatalf("%s on %s is connected to %q", o.party, o.validator, got)
	}
}

func (j *journey) requireBalance(o owner, atLeast int64) *big.Rat {
	j.Helper()
	ledger, party, err := j.as(o)
	j.Must(err)
	balance, err := ledger.AmuletBalance(party)
	j.Must(err)
	if balance.Cmp(big.NewRat(atLeast, 1)) < 0 {
		j.Fatalf("%s holds %s Amulet, want at least %d", o.party, balance.FloatString(10), atLeast)
	}
	return balance
}

func (j *journey) create(p project, o owner, alias string) error {
	ledger, party, err := j.as(o)
	if err != nil {
		return err
	}
	connected, err := j.ledgers[o.validator].Synchronizers(party)
	if err != nil {
		return err
	}
	return ledger.CreateOn(connected[alias], party, p.packageID()+":Main:Note", map[string]any{"owner": party, "text": alias})
}

func (j *journey) requireVetted(p project, o owner, aliases ...string) {
	j.Helper()
	for _, alias := range aliases {
		j.Eventually(settle, fmt.Sprintf("%s creates a contract of %s on %s", o.user, p.name, alias), func() error {
			return j.create(p, o, alias)
		})
	}
}

func (j *journey) requireNotVetted(p project, o owner, alias string) {
	j.Helper()
	refusal := "has not vetted " + p.packageID()[:12]
	j.Eventually(settle, fmt.Sprintf("%s cannot create a contract of %s on %s", o.user, p.name, alias), func() error {
		err := j.create(p, o, alias)
		if err != nil && strings.Contains(err.Error(), refusal) {
			return nil
		}
		return fmt.Errorf("want a refusal with %q, got: %v", refusal, err)
	})
}

func (r report) problems() []string {
	if len(r.Checks) == 0 {
		return []string{"no checks"}
	}
	var out []string
	for _, c := range r.Checks {
		if c.Status != "pass" {
			out = append(out, strings.Join([]string{c.Status, c.Kind, c.Validator, c.Name}, " "))
		}
	}
	slices.Sort(out)
	return out
}

func (j *journey) requireChecks(problems ...string) {
	j.Helper()
	want, verified := 0, "passes when the ledger matches the file"
	if len(problems) > 0 {
		want, verified = exitCheck, "names exactly what is missing"
	}
	cli := j.TryCLI("localnet", "config", "verify", name, "--format", "json")
	web := j.web.Post("/api/instances/"+name+"/config/verify", struct{}{})
	if cli.ExitCode != want {
		j.Fatalf("config verify: exit %d, want %d\n%s\n%s", cli.ExitCode, want, cli.Stdout, cli.Stderr)
	}
	var viaCLI, viaWeb report
	cli.Decode(j.Harness, &viaCLI)
	web.Decode(j.Harness, &viaWeb)
	for surface, got := range map[string]report{"CLI": viaCLI, "Web UI": viaWeb} {
		if got.OK != (want == 0) || !slices.Equal(got.problems(), problems) {
			j.Fatalf("%s: ok=%t problems=%q, want %q", surface, got.OK, got.problems(), problems)
		}
	}
	cli.Verified(verified)
	web.Verified(verified)
}

func (j *journey) builtin() {
	var builtins struct {
		Builtins []struct {
			Name string `json:"name"`
			YAML string `json:"yaml"`
		} `json:"builtins"`
	}
	listed := j.web.Get("/api/config/builtins")
	listed.Decode(j.Harness, &builtins)
	yaml := ""
	for _, b := range builtins.Builtins {
		if b.Name == "multi-sync" {
			yaml = b.YAML + "\nspliceVersion: " + j.Version + "\n"
		}
	}
	if yaml == "" {
		j.Fatalf("no built-in multi-sync file in %+v", builtins)
	}
	localnet, path := j.Project("canton-"+builtinName), "/api/instances/"+builtinName
	j.Cleanup(func() { j.remove(builtinName, localnet) })
	j.Cleanup(func() {
		if j.Failed() {
			localnet.SaveLogs()
			j.web.Do(http.MethodDelete, path+"/up", "", nil)
		}
	})
	created := j.web.Post("/api/instances", map[string]string{"name": builtinName, "config_yaml": yaml})
	if created.Status != http.StatusAccepted {
		j.Fatalf("create: HTTP %d, want 202", created.Status)
	}
	created.Join(j.web.WaitDone(path + "/events"))
	localnet.RequireHealthy(readyTimeout, oneShots...)
	for validator, ledger := range j.ledgersOf(builtinName, "app-provider", "app-user") {
		connected, err := ledger.Synchronizers("")
		j.Must(err)
		if got := slices.Sorted(maps.Keys(connected)); !slices.Equal(got, []string{"app-synchronizer", "global"}) {
			j.Fatalf("%s is connected to %q", validator, got)
		}
	}
	var got report
	j.web.Post(path+"/config/verify", struct{}{}).Decode(j.Harness, &got)
	if !got.OK || len(got.problems()) > 0 {
		j.Fatalf("config verify: ok=%t problems=%q", got.OK, got.problems())
	}
	listed.Verified("the multi-sync file starts a LocalNet")
	created.Verified("config_yaml connects both validators to both synchronizers")
}
