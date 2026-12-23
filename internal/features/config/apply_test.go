package config

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

const minimalLab = "version: 1\nvalidators: 1\n"

type applyCalls struct {
	names  []string
	opts   []localnetconfig.ApplyOptions
	op     types.Operation
	exit   int
	busy   bool
	refuse error
}

func applying(exit int) (Deps, *applyCalls) {
	c := &applyCalls{exit: exit}
	return Deps{
		ApplyConfig: func(_ context.Context, _ progress.Progress, name string, opts localnetconfig.ApplyOptions) int {
			c.names, c.opts = append(c.names, name), append(c.opts, opts)
			return c.exit
		},
		RefuseApply: func(string, localnetconfig.ApplyOptions) error { return c.refuse },
		JobActive:   func(string) bool { return c.busy },
		StartJob: func(w http.ResponseWriter, _ *stream.Hub, _ string, op types.Operation, _ string, _ time.Duration, run func(context.Context, progress.Progress) int) {
			c.op = op
			w.WriteHeader(http.StatusAccepted)
			run(context.Background(), nil)
		},
	}, c
}

func TestApply_PassesTheFileAndTheFlags(t *testing.T) {
	isolate(t)
	seedInstance(t, "lab", nil)
	file := writeConfigFile(t, t.TempDir(), "name: named\n"+minimalLab)
	unnamed := writeConfigFile(t, t.TempDir(), minimalLab)
	for _, tc := range []struct {
		args  []string
		name  string
		phase string
		from  string
	}{
		{[]string{}, "lab", "", ""},
		{[]string{"lab", "--phase", "funding"}, "lab", "funding", ""},
		{[]string{"-f", file}, "named", "", file},
		{[]string{"other", "--file", file}, "other", "", file},
		{[]string{"--name", "other", "--file", file}, "other", "", file},
		{[]string{"--file", unnamed}, "lab", "", unnamed},
		{[]string{"--file", "default"}, "lab", "", "builtin:default"},
	} {
		deps, calls := applying(exitcode.ExitCheckFailed)
		code, _, errw := runWith(t, deps, append([]string{"apply"}, tc.args...)...)
		if code != exitcode.ExitCheckFailed || len(calls.opts) != 1 {
			t.Errorf("%q: exit %d, calls %v: %s", tc.args, code, calls.names, errw)
			continue
		}
		opts, source := calls.opts[0], ""
		if opts.Input != nil {
			source = opts.Input.Source
		}
		if calls.names[0] != tc.name || opts.Phase != tc.phase || source != tc.from || opts.Replaces() {
			t.Errorf("%q: applied %q to %s with phase %q", tc.args, source, calls.names[0], opts.Phase)
		}
	}
}

func TestApply_RefusesBadArguments(t *testing.T) {
	isolate(t)
	file := writeConfigFile(t, t.TempDir(), minimalLab)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{}, "no LocalNet"},
		{[]string{"lab", "--file", filepath.Join(filepath.Dir(file), "missing.yaml")}, "read the LocalNet config"},
		{[]string{"lab", "--file", ""}, "read the LocalNet config"},
		{[]string{"--file", file}, "no LocalNet"},
		{[]string{"Not_A_Label", "--file", file}, "Not_A_Label"},
		{[]string{"lab", "--name", "lab"}, "not both"},
		{[]string{"lab", "--progress", "loud"}, "loud"},
	} {
		deps, calls := applying(exitcode.ExitSuccess)
		if code, _, errw := runWith(t, deps, append([]string{"apply"}, tc.args...)...); code != exitcode.ExitUserError || !strings.Contains(strings.ToLower(errw), strings.ToLower(tc.want)) || calls.names != nil {
			t.Errorf("%q: exit %d, calls %v: %s", tc.args, code, calls.names, errw)
		}
	}
}

func postApply(t *testing.T, hub *stream.Hub, deps Deps, name, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	Mount(mux, hub, deps)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/instances/"+name+"/config/apply", strings.NewReader(body)))
	return rec
}

func bodyOf(t *testing.T, req types.LocalNetConfigApplyRequest) string {
	t.Helper()
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func newHub(t *testing.T) *stream.Hub {
	t.Helper()
	hub := stream.New()
	t.Cleanup(hub.Close)
	return hub
}

func TestApplyRoute_RunsTheJobOfTheRequest(t *testing.T) {
	isolate(t)
	hub, dir := newHub(t), t.TempDir()
	builtin, err := localnetconfig.InitYAML("default")
	if err != nil {
		t.Fatal(err)
	}
	project := localnetconfig.CurrentProject()
	input := func(yaml, source string, dirs ...string) *localnetconfig.Input {
		return &localnetconfig.Input{YAML: []byte(yaml), Source: source, Dirs: dirs, Project: project}
	}
	for name, tc := range map[string]struct {
		req  types.LocalNetConfigApplyRequest
		op   types.Operation
		want localnetconfig.ApplyOptions
	}{
		"saved file": {types.LocalNetConfigApplyRequest{}, types.OperationApply, localnetconfig.ApplyOptions{}},
		"phase":      {types.LocalNetConfigApplyRequest{Phase: "funding"}, types.OperationApply, localnetconfig.ApplyOptions{Phase: "funding"}},
		"file": {types.LocalNetConfigApplyRequest{YAML: minimalLab, BaseDir: dir}, types.OperationApply,
			localnetconfig.ApplyOptions{Input: input(minimalLab, "", dir)}},
		"apply restart": {types.LocalNetConfigApplyRequest{YAML: minimalLab, ApplyRestart: true}, types.OperationUp,
			localnetconfig.ApplyOptions{Input: input(minimalLab, ""), ApplyRestart: true}},
		"recreate": {types.LocalNetConfigApplyRequest{YAML: string(builtin), Recreate: true}, types.OperationUp,
			localnetconfig.ApplyOptions{Input: input(string(builtin), "builtin:default"), Recreate: true}},
	} {
		deps, calls := applying(exitcode.ExitSuccess)
		w := postApply(t, hub, deps, "lab", bodyOf(t, tc.req))
		if w.Code != http.StatusAccepted || calls.op != tc.op || !slices.Equal(calls.names, []string{"lab"}) || !reflect.DeepEqual(calls.opts[0], tc.want) {
			t.Errorf("%s: status %d, operation %q, calls %v with %+v: %s", name, w.Code, calls.op, calls.names, calls.opts, w.Body)
		}
	}
	deps, calls := applying(exitcode.ExitSuccess)
	if w := postApply(t, hub, deps, "lab", ""); w.Code != http.StatusAccepted || len(calls.names) != 1 {
		t.Errorf("no body: status %d, calls %v", w.Code, calls.names)
	}
}

func TestApplyRoute_Refusals(t *testing.T) {
	isolate(t)
	hub := newHub(t)
	for name, tc := range map[string]struct {
		instance, body string
		change         func(*applyCalls)
		status         int
		says           string
	}{
		"both flags":         {body: `{"apply_restart":true,"recreate":true}`, status: http.StatusBadRequest, says: "exclude each other"},
		"phase and recreate": {body: `{"recreate":true,"phase":"funding"}`, status: http.StatusBadRequest, says: "cannot be combined"},
		"phase and restart":  {body: `{"apply_restart":true,"phase":"funding"}`, status: http.StatusBadRequest, says: "cannot be combined"},
		"unknown phase":      {body: `{"phase":"minting"}`, status: http.StatusBadRequest, says: "parties, users, wallets, funding, packages, vetting"},
		"relative folder":    {body: `{"yaml":"version: 1\n","base_dir":"lab"}`, status: http.StatusBadRequest, says: "absolute path"},
		"folder of no file":  {body: `{"base_dir":"/lab"}`, status: http.StatusBadRequest, says: "yaml is empty"},
		"relative package":   {body: `{"yaml":"version: 1\nvalidators: 1\npackages: [{dar: app.dar}]\n"}`, status: http.StatusBadRequest, says: "send the folder of the file as base_dir"},
		"unknown key":        {body: `{"bogus":1}`, status: http.StatusBadRequest, says: "invalid request body"},
		"not a name":         {instance: "Bad_Name", body: `{}`, status: http.StatusBadRequest, says: "invalid instance name"},
		"too large":          {body: `{"yaml":"` + strings.Repeat("a", bodyMax) + `"}`, status: http.StatusRequestEntityTooLarge, says: "256 KiB"},
		"another operation":  {body: `{}`, change: func(c *applyCalls) { c.busy = true }, status: http.StatusConflict, says: "INSTANCE_CREATING"},
		"unknown instance":   {body: `{}`, change: func(c *applyCalls) { c.refuse = registry.ErrNotFound }, status: http.StatusNotFound, says: "lab not registered"},
		"plain instance":     {body: `{}`, change: func(c *applyCalls) { c.refuse = localnetconfig.ErrNotFromFile }, status: http.StatusConflict, says: "lab: "},
		"stopped": {body: `{}`, change: func(c *applyCalls) {
			c.refuse = progress.WithCode(errors.New("lab is stopped"), "INSTANCE_NOT_RUNNING")
		}, status: http.StatusConflict, says: "INSTANCE_NOT_RUNNING"},
	} {
		deps, calls := applying(exitcode.ExitSuccess)
		if tc.change != nil {
			tc.change(calls)
		}
		if tc.instance == "" {
			tc.instance = "lab"
		}
		w := postApply(t, hub, deps, tc.instance, tc.body)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.says) || calls.names != nil {
			t.Errorf("%s: status %d, calls %v: %s", name, w.Code, calls.names, w.Body)
		}
	}
	deps, _ := applying(exitcode.ExitSuccess)
	if w := postApply(t, nil, deps, "lab", `{}`); w.Code != http.StatusServiceUnavailable {
		t.Errorf("without a progress stream: status %d: %s", w.Code, w.Body)
	}
}
