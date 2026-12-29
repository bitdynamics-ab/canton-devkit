package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"net/http"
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
	Failed int     `json:"failed"`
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

	j.Step("both surfaces write, describe and check a file", func() { j.offline(file) })

	j.Cleanup(func() {
		if j.Failed() {
			j.localnet.SaveLogs()
		}
		j.TryCLI("localnet", "remove", name, "--force")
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
		balance = j.requireBalance(alice, 1000)
		j.requireChecks(true)
		up.Verified("-f creates the validators, synchronizers, parties, users, balance and project package on the ledger")
	})

	j.Step("config verify finds a package that is no longer vetted, and up repairs it", func() {
		exchange := j.ledgers["exchange"]
		connected, err := exchange.Synchronizers("")
		j.Must(err)
		j.Must(exchange.Unvet(connected["global"], j.app.packageID()))
		j.requireNotVetted(j.app, bob, "global")
		j.requireChecks(false, "vetting exchange "+projectPackage+" on global")
		j.CLI("localnet", "down", name)
		up := j.CLI("localnet", "up", name)
		j.localnet.RequireHealthy(readyTimeout, oneShots...)
		j.connect()
		j.requireVetted(j.app, bob, "global", settlement)
		if again := j.requireBalance(alice, 1000); again.Cmp(new(big.Rat).Add(balance, big.NewRat(500, 1))) > 0 {
			j.Fatalf("alice was funded twice: %s, then %s", balance.FloatString(2), again.FloatString(2))
		}
		j.requireChecks(true)
		up.Verified("without -f creates again only what is missing")
	})

	j.Step("up -f applies what was added to the file", func() {
		dar, err := filepath.Rel(j.app.dir, j.external.dar())
		j.Must(err)
		j.app.write("localnet.yaml", fmt.Sprintf(changedFile, j.Version, dar))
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
		j.requireChecks(true)
		up.Verified("-f adds a party, a user, a balance and a DAR vetted per synchronizer")
	})

	j.Step("up -f refuses a change that needs a new network", func() {
		j.CLI("localnet", "down", name)
		more := strings.Replace(fmt.Sprintf(firstFile, j.Version), "validators:\n", "validators:\n"+anotherValidator, 1)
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
		if left := len(j.localnet.Containers()) + len(j.localnet.Volumes()) + len(j.localnet.Networks()); left != 0 {
			j.Fatalf("remove left %d Docker resources", left)
		}
	})

	j.Step("the Web UI creates the built-in multi-sync LocalNet", j.builtin)
}

func (j *journey) selectVersion() {
	var versions struct {
		Versions []harness.CatalogueVersion `json:"versions"`
	}
	j.CLI("localnet", "versions", "--offline", "--format", "json").Decode(j.Harness, &versions)
	j.SelectVersion(versions.Versions)
}

func (j *journey) offline(file string) {
	starter := filepath.Join(j.TempDir(), "localnet.yaml")
	written := j.CLI("localnet", "config", "init", "--profile", "multi-sync", "--out", starter)
	j.CLI("localnet", "config", "validate", starter)
	if j.TryCLI("localnet", "config", "init", "--out", starter).ExitCode != exitUserError {
		j.Fatal("config init replaced an existing file")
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
	fromWeb := j.web.Post("/api/config/plan", map[string]string{"yaml": fmt.Sprintf(firstFile, j.Version), "base_dir": j.app.dir})
	fromWeb.Decode(j.Harness, &planWeb)
	var direct planReport
	j.CLI("localnet", "config", "plan", file, "--format", "json").Decode(j.Harness, &direct)
	if !planWeb.Valid || planWeb.Plan.Digest != direct.Plan.Digest {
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

func (j *journey) as(o owner) (harness.Ledger, string) {
	j.Helper()
	party, err := j.ledgers[o.validator].PartyID(o.party)
	j.Must(err)
	ledger, err := j.ledgers[o.validator].As(o.user)
	j.Must(err)
	return ledger, party
}

func (j *journey) requireSynchronizers(o owner) {
	j.Helper()
	_, party := j.as(o)
	connected, err := j.ledgers[o.validator].Synchronizers(party)
	j.Must(err)
	if got := slices.Sorted(maps.Keys(connected)); !slices.Equal(got, []string{"global", settlement}) {
		j.Fatalf("%s on %s is connected to %q", o.party, o.validator, got)
	}
}

func (j *journey) requireBalance(o owner, atLeast int64) *big.Rat {
	j.Helper()
	ledger, party := j.as(o)
	balance, err := ledger.AmuletBalance(party)
	j.Must(err)
	if balance.Cmp(big.NewRat(atLeast, 1)) < 0 {
		j.Fatalf("%s holds %s Amulet, want at least %d", o.party, balance.FloatString(10), atLeast)
	}
	return balance
}

func (j *journey) create(p project, o owner, alias string) error {
	j.Helper()
	ledger, party := j.as(o)
	connected, err := j.ledgers[o.validator].Synchronizers(party)
	j.Must(err)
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
	err := j.create(p, o, alias)
	if err == nil {
		j.Fatalf("%s created a contract of %s on %s, where it is not vetted", o.user, p.name, alias)
	}
	if !strings.Contains(err.Error(), "has not vetted "+p.packageID()[:12]) {
		j.Fatalf("refused for another reason than vetting: %v", err)
	}
}

func (j *journey) requireChecks(ok bool, failures ...string) {
	j.Helper()
	want := 0
	if !ok {
		want = exitCheck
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
		var failed []string
		for _, c := range got.Checks {
			if c.Status == "fail" {
				failed = append(failed, c.Kind+" "+c.Validator+" "+c.Name)
			}
		}
		slices.Sort(failed)
		if got.OK != ok || !slices.Equal(failed, failures) {
			j.Fatalf("%s: ok=%t failures=%q, want ok=%t failures=%q", surface, got.OK, failed, ok, failures)
		}
	}
	verified := map[bool]string{true: "passes when the ledger matches the file", false: "names exactly what is missing"}[ok]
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
	j.Cleanup(func() {
		if j.Failed() {
			localnet.SaveLogs()
		}
		j.TryCLI("localnet", "remove", builtinName, "--force")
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
	if !got.OK {
		j.Fatalf("config verify: %+v", got)
	}
	listed.Verified("the multi-sync file starts a LocalNet")
	created.Verified("config_yaml connects both validators to both synchronizers")
}
