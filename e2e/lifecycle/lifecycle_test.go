package lifecycle

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

const (
	name         = "e2e"
	readyTimeout = 5 * time.Minute
	probeWindow  = 2 * time.Minute
)

type journey struct {
	*harness.Harness
	d       driver
	project harness.Project
	holder  string
}

func TestLifecycleCLI(t *testing.T) {
	h := harness.New(t, "lifecycle-cli")
	j := &journey{Harness: h, d: cliDriver{h}}
	j.Step("a missing Docker is explained", func() {
		doctor := h.TryCLIWithoutDocker("localnet", "doctor")
		if doctor.ExitCode != 2 || !strings.Contains(doctor.Stdout+doctor.Stderr, "not found in PATH") {
			h.Fatalf("doctor without Docker: exit %d\n%s%s", doctor.ExitCode, doctor.Stdout, doctor.Stderr)
		}
		doctor.Verified("fails and names the missing Docker CLI")
	})
	j.run(func(before map[string]harness.Container) {
		j.Step("restart keeps the containers and their data", func() {
			call := h.CLI("localnet", "restart", name)
			after := j.project.RequireHealthy(readyTimeout)
			j.project.RequireSameContainers(before, after)
			for service, c := range after {
				if !c.StartedAt.After(before[service].StartedAt) {
					h.Fatalf("%s was not restarted", service)
				}
			}
			call.Verified("every container restarted in place")
		})
		j.Step("restart --service touches one service", func() {
			before := j.project.Containers()
			call := h.CLI("localnet", "restart", name, "--service", "nginx")
			after := j.project.RequireHealthy(readyTimeout)
			j.requireOnlyRestarted("nginx", before, after)
			call.Verified("restarts only the named service")
		})
		j.Step("logs cover every service", func() {
			logs := h.CLI("localnet", "logs", name, "--tail", "20")
			for _, service := range []string{"canton", "splice", "postgres"} {
				if !strings.Contains(logs.Stdout, service) {
					h.Fatalf("logs do not mention %s", service)
				}
			}
			logs.Verified("prints lines from the core services")
			one := h.CLI("localnet", "logs", name, "--tail", "20", "--service", "postgres")
			for line := range strings.Lines(one.Stdout) {
				if source, _, _ := strings.Cut(line, "|"); !strings.Contains(source, "postgres") {
					h.Fatalf("--service postgres printed %q", line)
				}
			}
			if one.Stdout == "" {
				h.Fatal("--service postgres printed nothing")
			}
			one.Verified("prints only the named service")
		})
	})
}

func TestLifecycleWeb(t *testing.T) {
	h := harness.New(t, "lifecycle-web")
	web := h.StartWeb()
	j := &journey{Harness: h, d: webDriver{h, web}}
	j.run(func(before map[string]harness.Container) {
		j.Step("recreate replaces the containers and keeps the data", func() {
			call := web.Post(instancePath+"/recreate", struct{}{}).
				Join(web.WaitDone(instancePath + "/events"))
			after := j.project.RequireHealthy(readyTimeout)
			for service, c := range after {
				if c.ID == before[service].ID {
					h.Fatalf("%s was not recreated", service)
				}
			}
			call.Verified("every container is new and healthy")
		})
	})
}

func (j *journey) run(surfaceOnly func(before map[string]harness.Container)) {
	versions, call := j.d.Versions()
	j.SelectVersion(versions)
	call.Verified("lists the catalogue used to pick the release")

	j.Cleanup(func() {
		if j.project.Name == "" {
			j.project = j.Project("canton-" + name)
		}
		if j.Failed() {
			j.project.SaveLogs()
		}
		j.TryCLI("localnet", "remove", name, "--force")
	})

	j.Step("doctor accepts this machine", func() {
		report, call := j.d.Doctor()
		if !report.OK || len(report.Sections) == 0 {
			j.Fatalf("doctor reports %+v", report)
		}
		call.Verified("passes on a machine that then boots LocalNet")
	})

	j.Step("an unknown version is refused", func() {
		call := j.d.UpRefused("e2e-unknown", "0.0.1")
		list, _ := j.d.List()
		if len(list.Instances) != 0 {
			j.Fatalf("a refused up registered %+v", list.Instances)
		}
		call.Verified("refuses an unknown version and registers nothing")
	})

	var containers map[string]harness.Container
	j.Step("up creates a healthy LocalNet", func() {
		call := j.d.Up(j.Version)
		status := j.requireStatus("running")
		if status.SpliceVersion != j.Version {
			j.Fatalf("instance runs Splice %s, want %s", status.SpliceVersion, j.Version)
		}
		j.project = j.Project(status.ComposeProject)
		containers = j.project.RequireHealthy(readyTimeout)
		call.Verified("every container is healthy on the requested version")
	})

	j.Step("containers match Docker", func() { j.requireContainers(containers) })
	j.Step("every published URL answers", j.requireEndpoints)
	j.Step("every role's token works on its own ledger", j.requireTokens)

	var before []harness.Holding
	j.Step("a token lands on the ledger", func() {
		token, call := j.d.Demo("KEEP", "1000")
		j.holder = token.Holder.PartyID
		before = j.requireAmounts("1000")
		call.Verified("the holder's contract is on the ledger")
	})

	j.Step("container restart touches one container", func() {
		call := j.d.RestartContainer(containers["nginx"])
		after := j.project.RequireHealthy(readyTimeout)
		j.requireOnlyRestarted("nginx", containers, after)
		call.Verified("only the named container restarted")
	})

	j.Step("status follows a container that dies", func() {
		j.Docker("stop", containers["nginx"].ID)
		call := j.d.Reconcile()
		j.waitStatus("partial")
		j.Docker("start", containers["nginx"].ID)
		j.project.RequireHealthy(readyTimeout)
		call.Join(j.d.Reconcile())
		j.waitStatus("running")
		call.Verified("status tracks containers changed outside DevKit")
	})

	j.Step("pause and resume", func() {
		pause := j.d.Pause()
		j.project.RequireAll("paused")
		j.d.Reconcile()
		j.requireStatus("paused")
		pause.Verified("every container is paused and stays reported as paused")
		resume := j.d.Resume()
		j.project.RequireSameContainers(containers, j.project.RequireHealthy(readyTimeout))
		j.waitStatus("running")
		j.requireHoldings(before)
		resume.Verified("the same containers run with the same contracts")
	})

	j.Step("stop and start", func() {
		stop := j.d.Stop()
		j.project.RequireSameContainers(containers, j.project.RequireAll("exited"))
		j.requireStatus("stopped")
		stop.Verified("every container is stopped but kept")
		start := j.d.Start()
		j.project.RequireSameContainers(containers, j.project.RequireHealthy(readyTimeout))
		j.waitStatus("running")
		j.requireHoldings(before)
		start.Verified("the same containers run with the same contracts")
	})

	j.Step("down removes containers and start brings them back", func() {
		volumes := j.project.Volumes()
		bystander := j.StartBystander(containers["nginx"].Image)
		down := j.d.Down()
		bystander.RequireRunning()
		j.requireNoContainers()
		if got := j.project.Volumes(); len(got) == 0 || !slices.Equal(got, volumes) {
			j.Fatalf("volumes after down: %v, want %v", got, volumes)
		}
		j.requireStatus("stopped")
		down.Verified("only its own containers are gone and volumes are kept")
		start := j.d.Start()
		j.project.RequireHealthy(readyTimeout)
		j.waitStatus("running")
		j.requireHoldings(before)
		start.Verified("removed containers are recreated with the same contracts")
	})

	j.Step("snapshot and restore", func() {
		archive := j.OutputPath("snapshot.tgz")
		defer func() { _ = os.Remove(archive) }()
		snapshot := j.d.Snapshot(archive)
		j.project.RequireHealthy(readyTimeout)
		j.waitStatus("running")
		j.requireHoldings(before)
		j.d.Demo("DISCARD", "5")
		j.requireAmounts("1000", "5")
		refused := j.d.RestoreRefused(archive)
		j.project.RequireHealthy(readyTimeout)
		j.requireAmounts("1000", "5")
		refused.Verified("refuses to overwrite a running instance and leaves it alone")
		j.d.Down()
		restore := j.d.Restore(archive)
		up := j.d.UpAgain()
		j.project.RequireHealthy(readyTimeout)
		j.waitStatus("running")
		j.requireHoldings(before)
		for _, call := range []*harness.Call{snapshot, restore, up} {
			call.Verified("the ledger returns to exactly the snapshot's contracts")
		}
	})

	j.Step("published URLs still answer", j.requireEndpoints)
	surfaceOnly(j.project.RequireHealthy(readyTimeout))
	j.waitStatus("running")
	j.Step("contracts survive", func() { j.requireHoldings(before) })

	j.Step("remove leaves nothing behind", func() {
		j.d.RemoveRefused().Verified("refuses a running instance without force")
		j.project.RequireHealthy(readyTimeout)
		remove := j.d.Remove()
		j.requireNoContainers()
		if volumes, networks := j.project.Volumes(), j.project.Networks(); len(volumes)+len(networks) > 0 {
			j.Fatalf("left behind volumes %v, networks %v", volumes, networks)
		}
		j.d.RequireUnknown().Verified("reports a removed instance as unknown")
		list, call := j.d.List()
		if len(list.Instances) != 0 {
			j.Fatalf("removed instance is still listed: %+v", list.Instances)
		}
		call.Verified("a removed instance is gone")
		remove.Verified("containers, volumes, networks and registry entry are gone")
	})
}

func (j *journey) requireOnlyRestarted(service string, before, after map[string]harness.Container) {
	j.Helper()
	j.project.RequireSameContainers(before, after)
	for name, c := range after {
		if restarted := !c.StartedAt.Equal(before[name].StartedAt); restarted != (name == service) {
			j.Fatalf("%s restarted=%t", name, restarted)
		}
	}
}

func (j *journey) requireTokens() {
	j.Helper()
	vars, _ := j.d.Env()
	for role, key := range map[string]string{
		"sv": "SV", "app-provider": "APP_PROVIDER", "app-user": "APP_USER",
	} {
		token, call := j.d.Token(role)
		ledger := harness.Ledger{URL: vars["CANTON_"+key+"_JSON_LEDGER_API_URL"], Token: token}
		if err := ledger.Authenticate(); err != nil {
			j.Fatalf("%s token: %v", role, err)
		}
		ledger.Token = "invalid"
		if ledger.Authenticate() == nil {
			j.Fatalf("the %s ledger accepts any token", role)
		}
		call.Verified("the " + role + " token authenticates against its ledger")
	}
}

func (j *journey) requireNoContainers() {
	j.Helper()
	if got := j.project.Containers(); len(got) != 0 {
		j.Fatalf("containers left: %v", got)
	}
}

func (j *journey) checkStatus(want string) (instance, *harness.Call, error) {
	j.Helper()
	status, call := j.d.Status()
	list, listCall := j.d.List()
	if status.Status != want {
		return status, nil, fmt.Errorf("status reports %q, want %q", status.Status, want)
	}
	if len(list.Instances) != 1 || list.Instances[0].Name != name || list.Instances[0].Status != want {
		return status, nil, fmt.Errorf("list reports %+v, want one %q instance", list.Instances, want)
	}
	return status, call.Join(listCall), nil
}

func (j *journey) requireStatus(want string) instance {
	j.Helper()
	status, call, err := j.checkStatus(want)
	j.Must(err)
	call.Verified("reports " + want + " when Docker does")
	return status
}

func (j *journey) waitStatus(want string) {
	j.Helper()
	j.Eventually(probeWindow, "status is "+want, func() error {
		_, call, err := j.checkStatus(want)
		if err == nil {
			call.Verified("reports " + want + " when Docker does")
		}
		return err
	})
}

func (j *journey) requireContainers(want map[string]harness.Container) {
	j.Helper()
	list, call := j.d.Containers()
	if len(list.Containers) != len(want) {
		j.Fatalf("lists %d containers, Docker has %d", len(list.Containers), len(want))
	}
	for _, c := range list.Containers {
		if want[c.Service].Status != c.State {
			j.Fatalf("%s is listed as %s, Docker says %s", c.Service, c.State, want[c.Service].Status)
		}
	}
	call.Verified("lists the same containers and states as Docker")

	logs, call := j.d.ContainerLogs(want["postgres"])
	if !strings.Contains(logs, "database system") {
		j.Fatalf("postgres logs lack the startup message:\n%s", logs)
	}
	call.Verified("returns the container's own log lines")
}

func (j *journey) requireEndpoints() {
	j.Helper()
	status, statusCall := j.d.Status()
	vars, envCall := j.d.Env()
	if len(status.Endpoints) == 0 {
		j.Fatal("status lists no endpoints")
	}
	for _, role := range []string{"SV", "APP_PROVIDER", "APP_USER"} {
		for _, api := range []string{"JSON", "GRPC"} {
			if key := "CANTON_" + role + "_" + api + "_LEDGER_API_URL"; vars[key] == "" {
				j.Fatalf("env has no %s", key)
			}
		}
	}
	j.Eventually(probeWindow, "every published URL answers", func() error {
		var errs []error
		for _, e := range status.Endpoints {
			if err := harness.ProbeEndpoint(e.Key, e.URL); err != nil {
				errs = append(errs, fmt.Errorf("status %s: %w", e.Key, err))
			}
		}
		for key, url := range vars {
			var err error
			switch {
			case strings.HasSuffix(key, "_JSON_LEDGER_API_URL"):
				err = harness.ProbeJSONLedger(url)
			case strings.HasSuffix(key, "_GRPC_LEDGER_API_URL"):
				err = harness.ProbeGRPCLedger(url)
			case strings.HasSuffix(key, "_URL"):
				err = harness.ProbeHTTP(url)
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("env %s: %w", key, err))
			}
		}
		return errors.Join(errs...)
	})
	statusCall.Verified("every listed endpoint answers")
	envCall.Verified("every exported URL answers")
}

func (j *journey) holdings() ([]harness.Holding, *harness.Call, error) {
	vars, _ := j.d.Env()
	token, call := j.d.Token("app-provider")
	ledger := harness.Ledger{URL: vars["CANTON_APP_PROVIDER_JSON_LEDGER_API_URL"], Token: token}
	holdings, err := ledger.Holdings(j.holder)
	return holdings, call, err
}

func (j *journey) requireHoldings(want []harness.Holding) {
	j.Helper()
	j.Eventually(probeWindow, "the ledger holds the expected contracts", func() error {
		got, call, err := j.holdings()
		if err != nil {
			return err
		}
		if !slices.Equal(got, want) {
			return fmt.Errorf("holdings %+v, want %+v", got, want)
		}
		call.Verified("the token reads contracts from the ledger")
		return nil
	})
}

func (j *journey) requireAmounts(want ...string) []harness.Holding {
	j.Helper()
	slices.Sort(want)
	var got []harness.Holding
	j.Eventually(probeWindow, "the ledger shows the minted amounts", func() error {
		var err error
		if got, _, err = j.holdings(); err != nil {
			return err
		}
		var amounts []string
		for _, holding := range got {
			amounts = append(amounts, holding.Amount)
		}
		slices.Sort(amounts)
		if !slices.Equal(amounts, want) {
			return fmt.Errorf("amounts %v, want %v", amounts, want)
		}
		return nil
	})
	return got
}
