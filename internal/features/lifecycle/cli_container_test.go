package lifecycle

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func runContainerList(t *testing.T, args ...string) string {
	t.Helper()
	cmd := ContainerCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"list"}, args...))
	if err := cmd.Execute(); err != nil {
		t.Fatalf("container list: %v\n%s", err, out.String())
	}
	return out.String()
}

func TestContainerList_TellsFinishedOneShotsFromFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake docker is a shell script")
	}
	seedMultiSyncInstance(t, "cl-ms", registry.StatusRunning)
	bin := t.TempDir()
	script := `#!/bin/sh
echo '{"Name":"a","Service":"canton","State":"exited","Status":"Exited (0) 1 minute ago","ExitCode":0}'
echo '{"Name":"b","Service":"multi-sync-ready","State":"exited","Status":"Exited (0) 1 minute ago","ExitCode":0}'
echo '{"Name":"c","Service":"multi-sync-startup","State":"exited","Status":"Exited (1) 1 minute ago","ExitCode":1}'
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	rows := map[string]string{}
	for _, line := range strings.Split(runContainerList(t, "cl-ms"), "\n") {
		for _, service := range []string{"canton", "multi-sync-ready", "multi-sync-startup"} {
			if strings.Contains(line, " "+service+" ") {
				rows[service] = line
			}
		}
	}
	for service, want := range map[string][2]string{
		"canton":             {"✕", " exited "},
		"multi-sync-ready":   {"✓", " completed "},
		"multi-sync-startup": {"✕", " exited "},
	} {
		if !strings.Contains(rows[service], want[0]) || !strings.Contains(rows[service], want[1]) {
			t.Errorf("%s row = %q, want %q and %q", service, rows[service], want[0], want[1])
		}
	}

	var got struct {
		Containers []ContainerHealth `json:"containers"`
	}
	if err := json.Unmarshal([]byte(runContainerList(t, "cl-ms", "--format", "json")), &got); err != nil {
		t.Fatal(err)
	}
	verdicts := map[string]docker.Verdict{}
	for _, c := range got.Containers {
		verdicts[c.Service] = c.Verdict
	}
	if verdicts["canton"] != docker.VerdictFailed || verdicts["multi-sync-ready"] != docker.VerdictCompleted || verdicts["multi-sync-startup"] != docker.VerdictFailed {
		t.Errorf("verdicts = %v", verdicts)
	}
}
