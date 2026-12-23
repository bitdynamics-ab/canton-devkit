package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/spf13/cobra"
)

func commandTree() *cobra.Command {
	root := &cobra.Command{Use: "localnet", SilenceErrors: true, SilenceUsage: true}
	for _, c := range Commands() {
		root.AddCommand(c.New(CLI(false)))
	}
	return root
}

func TestCheckRemedies_NameCommandsOfOtherFeatures(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	root := commandTree()
	for _, line := range []string{
		"check lab --wait 10m",
		"doctor",
		"config apply lab",
		"config apply lab --file localnet.yaml",
		"logs lab --service canton",
		"refresh --name lab",
	} {
		cmd, rest, err := root.Find(strings.Fields(line))
		if err != nil || cmd == root {
			t.Errorf("%q names no command: %v", line, err)
			continue
		}
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.ParseFlags(rest); err != nil {
			t.Errorf("%q: %v", line, err)
			continue
		}
		if err := cmd.ValidateArgs(cmd.Flags().Args()); err != nil {
			t.Errorf("%q: %v", line, err)
		}
	}
}

func decodeReport(t *testing.T, data []byte) types.CheckReport {
	t.Helper()
	var r types.CheckReport
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		t.Fatalf("decode: %v\n%s", err, data)
	}
	r.StartedAt, r.DurationMS = "", 0
	for i := range r.Results {
		r.Results[i].DurationMS = 0
	}
	return r
}

func TestCheck_TheCLIAndTheAPIReportTheSame(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	s := registry.NewState("lab", "0.10.4")
	s.Status = registry.StatusStopped
	s.ComposeProject = "canton-lab"
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}

	root := commandTree()
	var out, errw bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errw)
	root.SetArgs([]string{"check", "lab", "--format", "json"})
	var code exitcode.ExitCodeError
	if err := root.Execute(); !errors.As(err, &code) || int(code) != exitcode.ExitCheckFailed {
		t.Fatalf("check = %v: %s", err, errw.String())
	}
	cli := decodeReport(t, out.Bytes())

	mux := http.NewServeMux()
	Mount(mux, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/instances/lab/check", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET check = %d: %s", rec.Code, rec.Body)
	}
	if api := decodeReport(t, rec.Body.Bytes()); !reflect.DeepEqual(cli, api) {
		t.Errorf("CLI %+v\nAPI %+v", cli, api)
	}
	if cli.Results[0].ID != "host.docker" || cli.Results[0].Status != types.CheckFail || !strings.Contains(cli.Results[0].Detail, "not found in PATH") {
		t.Errorf("host.docker = %+v", cli.Results[0])
	}
	if cli.Results[1].ID != "registry.state" || cli.Results[1].Status != types.CheckFail || cli.Results[1].Remediation[0] != "canton-devkit localnet start lab" {
		t.Errorf("registry.state = %+v", cli.Results[1])
	}
}
