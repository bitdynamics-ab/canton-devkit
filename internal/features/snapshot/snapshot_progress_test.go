package snapshot

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
	"github.com/spf13/cobra"
)

func decodeEvents(t *testing.T, out *bytes.Buffer) []types.ProgressEvent {
	t.Helper()
	var events []types.ProgressEvent
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		var ev types.ProgressEvent
		dec := json.NewDecoder(bytes.NewReader(sc.Bytes()))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&ev); err != nil {
			t.Fatalf("stdout line is not a ProgressEvent: %v\n%s", err, sc.Text())
		}
		events = append(events, ev)
	}
	return events
}

func structured(events []types.ProgressEvent) string {
	var parts []string
	for _, ev := range events {
		if ev.Kind != types.ProgressOutput {
			parts = append(parts, string(ev.Kind)+":"+ev.Step)
		}
	}
	return strings.Join(parts, " ")
}

func TestSnapshotAndRestore_JSONProgress(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4", registry.StatusRunning)
	installFake(t, &fakeArchiver{Dump: []byte("CREATE DATABASE x;\n"), DBCount: 2})

	dest := filepath.Join(t.TempDir(), "snap.tgz")
	var out bytes.Buffer
	prog := progress.NewJSONProgress(types.OperationSnapshot, "demo", &out)
	if code := runSnapshotWithProgress(context.Background(), prog, "demo", dest); code != exitcode.ExitSuccess {
		t.Fatalf("snapshot code = %d\n%s", code, out.String())
	}
	events := decodeEvents(t, &out)
	want := "step.started:preflight step.finished:preflight " +
		"step.started:quiesce step.finished:quiesce " +
		"step.started:dump_database step.finished:dump_database " +
		"step.started:write_archive step.finished:write_archive result: done:"
	if got := structured(events); got != want {
		t.Errorf("snapshot events\n got: %s\nwant: %s", got, want)
	}
	for _, ev := range events {
		if ev.Kind == types.ProgressResult {
			raw, _ := json.Marshal(ev.Result)
			var snap types.Snapshot
			if err := json.Unmarshal(raw, &snap); err != nil || snap.Instance != "demo" || snap.Database == nil || snap.Database.DatabaseCount != 2 {
				t.Errorf("result = %s (%v)", raw, err)
			}
		}
	}

	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4", registry.StatusStopped)
	installFake(t, &fakeArchiver{})
	out.Reset()
	prog = progress.NewJSONProgress(types.OperationRestore, "demo", &out)
	if code := runRestoreWithProgress(context.Background(), prog, registryDeps(), "demo", snapshotfile.Source{Path: dest}, false); code != exitcode.ExitSuccess {
		t.Fatalf("restore code = %d\n%s", code, out.String())
	}
	want = "step.started:preflight step.finished:preflight " +
		"step.started:validate_archive step.finished:validate_archive " +
		"step.started:restore_database step.finished:restore_database done:"
	if got := structured(decodeEvents(t, &out)); got != want {
		t.Errorf("restore events\n got: %s\nwant: %s", got, want)
	}
}

func TestSnapshot_JSONProgressFailsTheActiveStep(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedInstance(t, "demo", "0.6.4", registry.StatusRunning)
	installFake(t, &fakeArchiver{DumpErr: errors.New("pg_dumpall boom")})

	var out bytes.Buffer
	prog := progress.NewJSONProgress(types.OperationSnapshot, "demo", &out)
	if code := runSnapshotWithProgress(context.Background(), prog, "demo", filepath.Join(t.TempDir(), "s.tgz")); code != exitcode.ExitRuntimeFailure {
		t.Fatalf("code = %d", code)
	}
	events := decodeEvents(t, &out)
	last := events[len(events)-1]
	if last.Kind != types.ProgressStepFailed || last.Step != string(progress.StepDumpDatabase) ||
		last.Summary != "Dumping Postgres failed" || !strings.Contains(last.Cause, "pg_dumpall boom") {
		t.Errorf("last event = %+v", last)
	}
}

func TestRestore_JSONProgressFailsValidation(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	installFake(t, &fakeArchiver{})
	var out bytes.Buffer
	prog := progress.NewJSONProgress(types.OperationRestore, "demo", &out)
	missing := filepath.Join(t.TempDir(), "missing.tgz")
	if code := runRestoreWithProgress(context.Background(), prog, registryDeps(), "demo", snapshotfile.Source{Path: missing}, false); code != exitcode.ExitUserError {
		t.Fatalf("code = %d", code)
	}
	events := decodeEvents(t, &out)
	last := events[len(events)-1]
	if last.Kind != types.ProgressStepFailed || last.Step != string(progress.StepValidateArchive) {
		t.Errorf("last event = %+v", last)
	}
	if got := structured(events); !strings.HasPrefix(got, "step.started:preflight step.finished:preflight step.started:validate_archive") {
		t.Errorf("events = %s", got)
	}
}

func TestProgressFlag_RejectsUnknownMode(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	cases := map[string]struct {
		build func() *cobra.Command
		args  []string
	}{
		"snapshot": {Command, []string{"p2", "--to", "x.tgz", "--progress", "xml"}},
		"restore":  {func() *cobra.Command { return RestoreCommand(registryDeps()) }, []string{"p2", "--from", "x.tgz", "--progress", "xml"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cmd := c.build()
			var out, errBuf bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errBuf)
			cmd.SetArgs(c.args)
			err := cmd.Execute()
			var ece exitcode.ExitCodeError
			if !errors.As(err, &ece) || int(ece) != exitcode.ExitUserError {
				t.Fatalf("err = %v, want ExitUserError", err)
			}
			if !strings.Contains(errBuf.String(), `--progress must be one of text,json,github (got "xml")`) {
				t.Errorf("stderr = %q", errBuf.String())
			}
			if out.Len() != 0 {
				t.Errorf("stdout = %q, want empty", out.String())
			}
		})
	}
}
