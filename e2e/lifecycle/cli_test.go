package lifecycle

import (
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

type cliDriver struct{ h *harness.Harness }

func (d cliDriver) decode(into any, args ...string) *harness.Call {
	d.h.Helper()
	r := d.h.CLI(args...)
	r.Decode(d.h, into)
	return r.Call
}

func (d cliDriver) refused(reason string, args ...string) *harness.Call {
	d.h.Helper()
	r := d.h.TryCLI(args...)
	if r.ExitCode == 0 || !strings.Contains(r.Stdout+r.Stderr, reason) {
		d.h.Fatalf("%s: want a refusal mentioning %q, got exit %d\n%s%s",
			strings.Join(args, " "), reason, r.ExitCode, r.Stdout, r.Stderr)
	}
	return r.Call
}

func (d cliDriver) Versions() ([]harness.CatalogueVersion, *harness.Call) {
	var v versionList
	c := d.decode(&v, "localnet", "versions", "--offline", "--format", "json")
	return v.Versions, c
}

func (d cliDriver) Doctor() (doctorReport, *harness.Call) {
	var r doctorReport
	c := d.decode(&r, "localnet", "doctor", "--version", d.h.Version, "--format", "json")
	return r, c
}

func (d cliDriver) UpRefused(instance, version string) *harness.Call {
	return d.refused(version, "localnet", "up", instance, "--version", version)
}

func (d cliDriver) Up(version string) *harness.Call {
	return d.h.CLI("localnet", "up", name, "--version", version).Call
}

func (d cliDriver) UpAgain() *harness.Call { return d.h.CLI("localnet", "up", name).Call }

func (d cliDriver) Status() (instance, *harness.Call) {
	var i instance
	c := d.decode(&i, "localnet", "status", name, "--format", "json")
	return i, c
}

func (d cliDriver) List() (instanceList, *harness.Call) {
	var l instanceList
	c := d.decode(&l, "localnet", "list", "--format", "json")
	return l, c
}

func (d cliDriver) Env() (map[string]string, *harness.Call) {
	var e envExport
	c := d.decode(&e, "localnet", "env", name, "--format", "json")
	return e.Vars, c
}

func (d cliDriver) Token(role string) (string, *harness.Call) {
	r := d.h.CLI("localnet", "creds", name, "--role", role, "--format", "raw")
	return strings.TrimSpace(r.Stdout), r.Call
}

func (d cliDriver) Containers() (containerList, *harness.Call) {
	var l containerList
	c := d.decode(&l, "localnet", "container", "list", name, "--format", "json")
	return l, c
}

func (d cliDriver) ContainerLogs(container harness.Container) (string, *harness.Call) {
	r := d.h.CLI("localnet", "container", "logs", name, container.Service)
	return r.Stdout, r.Call
}

func (d cliDriver) RestartContainer(container harness.Container) *harness.Call {
	return d.h.CLI("localnet", "container", "restart", name, container.Service).Call
}

func (d cliDriver) Reconcile() *harness.Call {
	return d.h.CLI("localnet", "refresh", "--name", name).Call
}

func (d cliDriver) Pause() *harness.Call  { return d.h.CLI("localnet", "pause", name).Call }
func (d cliDriver) Resume() *harness.Call { return d.h.CLI("localnet", "resume", name).Call }
func (d cliDriver) Stop() *harness.Call   { return d.h.CLI("localnet", "stop", name).Call }
func (d cliDriver) Start() *harness.Call  { return d.h.CLI("localnet", "start", name).Call }
func (d cliDriver) Down() *harness.Call   { return d.h.CLI("localnet", "down", name).Call }

func (d cliDriver) Snapshot(path string) *harness.Call {
	return d.h.CLI("localnet", "snapshot", name, "--to", path).Call
}

func (d cliDriver) Restore(path string) *harness.Call {
	return d.h.CLI("localnet", "restore", name, "--from", path).Call
}

func (d cliDriver) RestoreRefused(path string) *harness.Call {
	return d.refused("is running", "localnet", "restore", name, "--from", path)
}

func (d cliDriver) Demo(symbol, supply string) (demoToken, *harness.Call) {
	var t demoToken
	c := d.decode(&t, "localnet", "token", "demo", "--instance", name,
		"--symbol", symbol, "--supply", supply, "--format", "json")
	return t, c
}

func (d cliDriver) RemoveRefused() *harness.Call {
	return d.refused("is running", "localnet", "remove", name)
}

func (d cliDriver) Remove() *harness.Call {
	return d.h.CLI("localnet", "remove", name, "--force").Call
}

func (d cliDriver) RequireUnknown() *harness.Call {
	return d.refused("no LocalNet instance named", "localnet", "status", name)
}
