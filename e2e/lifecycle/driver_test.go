package lifecycle

import (
	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

type instance struct {
	Name           string `json:"name"`
	Status         string `json:"status"`
	SpliceVersion  string `json:"splice_version"`
	ComposeProject string `json:"compose_project"`
	Endpoints      []struct {
		Key string `json:"key"`
		URL string `json:"url"`
	} `json:"endpoints"`
}

type instanceList struct {
	Instances []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"instances"`
}

type envExport struct {
	Vars map[string]string `json:"vars"`
}

type versionList struct {
	Versions []harness.CatalogueVersion `json:"versions"`
}

type containerList struct {
	Containers []struct {
		Service string `json:"service"`
		State   string `json:"state"`
	} `json:"containers"`
}

type doctorReport struct {
	OK       bool `json:"ok"`
	Sections []struct {
		Checks []struct {
			Label  string `json:"label"`
			Result string `json:"result"`
		} `json:"checks"`
	} `json:"sections"`
}

type demoToken struct {
	Holder struct {
		PartyID string `json:"party_id"`
	} `json:"holder"`
}

type driver interface {
	Versions() ([]harness.CatalogueVersion, *harness.Call)
	Doctor() (doctorReport, *harness.Call)
	UpRefused(instance, version string) *harness.Call
	Up(version string) *harness.Call
	UpAgain() *harness.Call
	Status() (instance, *harness.Call)
	List() (instanceList, *harness.Call)
	Env() (map[string]string, *harness.Call)
	Token(role string) (string, *harness.Call)
	Containers() (containerList, *harness.Call)
	ContainerLogs(container harness.Container) (string, *harness.Call)
	RestartContainer(container harness.Container) *harness.Call
	Reconcile() *harness.Call
	Pause() *harness.Call
	Resume() *harness.Call
	Stop() *harness.Call
	Start() *harness.Call
	Down() *harness.Call
	Snapshot(path string) *harness.Call
	Restore(path string) *harness.Call
	RestoreRefused(path string) *harness.Call
	Demo(symbol, supply string) (demoToken, *harness.Call)
	RemoveRefused() *harness.Call
	Remove() *harness.Call
	RequireUnknown() *harness.Call
}
