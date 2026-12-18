package participants

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func seedParticipantsInstance(t *testing.T, name string) {
	t.Helper()
	s := registry.NewState(name, "0.10.4")
	s.Ports = map[string]int{
		"app_provider_ui":                 4445,
		"sv_ui":                           4480,
		"participant_ledger_app-provider": 3901,
		"participant_admin_app-provider":  3902,
		"participant_json_app-provider":   3975,
	}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
}

func TestRunParticipants_JSONMatchesTheReport(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedParticipantsInstance(t, "p3-one")

	var out, errw bytes.Buffer
	if code := run(&out, &errw, options{Format: "json"}); code != exitcode.ExitSuccess {
		t.Fatalf("exit %d: %s", code, errw.String())
	}
	var got types.ParticipantsResponse
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	state, err := registry.Read("p3-one")
	if err != nil {
		t.Fatal(err)
	}
	want := report(state)
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Errorf("CLI json = %s\nreport = %s", gotJSON, wantJSON)
	}
	if got.Instance != "p3-one" || got.DefaultParticipant != "app-provider" || len(got.Participants) != 3 {
		t.Errorf("report = %+v", got)
	}
}

func TestRunParticipants_Table(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	t.Setenv("NO_COLOR", "1")
	seedParticipantsInstance(t, "p3-one")

	var out, errw bytes.Buffer
	if code := run(&out, &errw, options{Name: "p3-one", Format: "table"}); code != exitcode.ExitSuccess {
		t.Fatalf("exit %d: %s", code, errw.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	var rows []string
	for _, l := range lines {
		if f := strings.Fields(l); len(f) > 0 && (f[0] == "app-provider" || f[0] == "app-user" || f[0] == "sv") {
			rows = append(rows, strings.Join(f, " "))
		}
	}
	want := []string{
		"app-provider validator * 3901 3902 3975 4445",
		"app-user validator - - - -",
		"sv sv - - - 4480",
	}
	if strings.Join(rows, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows:\n%s\nwant:\n%s\nfull output:\n%s", strings.Join(rows, "\n"), strings.Join(want, "\n"), out.String())
	}
}

func TestRunParticipants_InstanceSelection(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	var out, errw bytes.Buffer
	if code := run(&out, &errw, options{Format: "table"}); code != exitcode.ExitUserError || !strings.Contains(errw.String(), "no LocalNet instances registered") {
		t.Errorf("empty registry: exit %d, stderr %q", code, errw.String())
	}

	seedParticipantsInstance(t, "p3-one")
	seedParticipantsInstance(t, "p3-two")
	errw.Reset()
	if code := run(&out, &errw, options{Format: "table"}); code != exitcode.ExitUserError || !strings.Contains(errw.String(), "pass --name") {
		t.Errorf("two instances: exit %d, stderr %q", code, errw.String())
	}
	errw.Reset()
	if code := run(&out, &errw, options{Name: "p3-ghost", Format: "table"}); code != exitcode.ExitUserError || !strings.Contains(errw.String(), `No instance named "p3-ghost"`) {
		t.Errorf("unknown instance: exit %d, stderr %q", code, errw.String())
	}
}
