package check

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func runCommand(t *testing.T, deps Deps, args ...string) (int, string, string) {
	t.Helper()
	cmd := Command(deps)
	var out, errw bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errw)
	cmd.SetArgs(args)
	cmd.SetContext(context.Background())
	err := cmd.Execute()
	var code exitcode.ExitCodeError
	if err != nil && !errors.As(err, &code) {
		t.Fatalf("check %v: %v", args, err)
	}
	return int(code), out.String(), errw.String()
}

func TestCommand_PassesFlagsThrough(t *testing.T) {
	seedInstance(t, "lab")
	var got check.Request
	deps := Deps{CollectCheck: func(_ context.Context, _ string, req check.Request) (types.CheckReport, error) {
		got = req
		return reportWith("lab", passed, warned), nil
	}}
	file := filepath.Join(t.TempDir(), "report.xml")
	code, out, errw := runCommand(t, deps, "lab", "--format", "github", "--junit-file", file, "--only", "participant.alpha, ui.*,", "--skip", "ui.sv_ui", "--skip", " host", "--strict")
	if code != exitcode.ExitCheckFailed || !strings.Contains(out, "::error title=ui.sv_ui::no answer") {
		t.Errorf("exit %d\n%s%s", code, out, errw)
	}
	if !slices.Equal(got.Only, []string{"participant.alpha", "ui.*"}) || !slices.Equal(got.Skip, []string{"ui.sv_ui", "host"}) {
		t.Errorf("request %+v", got)
	}
	if data, err := os.ReadFile(file); err != nil || !strings.Contains(string(data), `<failure message="no answer"`) {
		t.Errorf("--junit-file: %v\n%s", err, data)
	}
}

func TestCommand_TakesTheNameAsAFlagOrAnArgument(t *testing.T) {
	seedInstance(t, "lab")
	other := registry.NewState("other", "0.10.4")
	if err := registry.Write(other); err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{"--name lab": "lab", "--name other": "other", "other": "other"} {
		var got string
		deps := Deps{CollectCheck: func(_ context.Context, name string, _ check.Request) (types.CheckReport, error) {
			got = name
			return reportWith(name, passed), nil
		}}
		if code, _, errw := runCommand(t, deps, strings.Fields(args)...); code != exitcode.ExitSuccess || got != want {
			t.Errorf("%s: exit %d, checked %q: %s", args, code, got, errw)
		}
	}
	deps := Deps{CollectCheck: func(context.Context, string, check.Request) (types.CheckReport, error) {
		t.Error("the checks ran although the instance is not clear")
		return types.CheckReport{}, nil
	}}
	if code, _, errw := runCommand(t, deps); code != exitcode.ExitUserError || errw == "" {
		t.Errorf("no name, two instances: exit %d, stderr %q", code, errw)
	}
}

func TestCommand_WaitRunsTheChecksAgain(t *testing.T) {
	seedInstance(t, "lab")
	broken, healthy := reportWith("lab", failed), reportWith("lab", passed)
	for name, tt := range map[string]struct {
		reports []types.CheckReport
		code    int
	}{
		"still failing": {[]types.CheckReport{broken}, exitcode.ExitTimeout},
		"back in time":  {[]types.CheckReport{broken, healthy}, exitcode.ExitSuccess},
	} {
		if code, _, errw := runCommand(t, collecting(tt.reports...), "lab", "--wait", "20ms"); code != tt.code || !strings.Contains(errw, "retrying until") {
			t.Errorf("%s: exit %d, want %d: %s", name, code, tt.code, errw)
		}
	}
}

func TestCommand_RefusesBadFlags(t *testing.T) {
	seedInstance(t, "lab")
	deps := Deps{CollectCheck: func(context.Context, string, check.Request) (types.CheckReport, error) {
		t.Error("the checks ran")
		return types.CheckReport{}, nil
	}}
	for args, want := range map[string]string{
		"lab --format yaml": "--format must be one of table,json,junit,github",
		"lab --wait -1s":    "--wait must not be negative",
		"lab --name other":  "not both",
		"Bad_Name":          "Bad_Name",
	} {
		if code, _, errw := runCommand(t, deps, strings.Fields(args)...); code != exitcode.ExitUserError || !strings.Contains(errw, want) {
			t.Errorf("%s: exit %d, stderr %q", args, code, errw)
		}
	}
}

func TestCommand_PrintsTheReportOfTheAPI(t *testing.T) {
	seedInstance(t, "lab")
	deps := collecting(reportWith("lab", passed, warned, failed))
	_, out, _ := runCommand(t, deps, "lab", "--format", "json")
	mux := http.NewServeMux()
	Mount(mux, deps)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/instances/lab/check", nil))

	var cli, api map[string]any
	if err := json.Unmarshal([]byte(out), &cli); err != nil {
		t.Fatalf("CLI: %v\n%s", err, out)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &api); err != nil {
		t.Fatalf("API: %v\n%s", err, rec.Body)
	}
	if !reflect.DeepEqual(cli, api) || cli["overall"] != "unhealthy" {
		t.Errorf("CLI %v\nAPI %v", cli, api)
	}
}
