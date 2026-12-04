package localnet

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/spf13/cobra"
)

func TestProgressFlag_RejectsUnknownMode(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	cases := map[string]struct {
		build func() *cobra.Command
		args  []string
	}{
		"up":       {buildUp, []string{"p2", "--progress", "xml"}},
		"down":     {buildDown, []string{"p2", "--progress", "xml"}},
		"snapshot": {buildSnapshot, []string{"p2", "--to", "x.tgz", "--progress", "xml"}},
		"restore":  {buildRestore, []string{"p2", "--from", "x.tgz", "--progress", "xml"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cmd := c.build()
			var out, errBuf bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errBuf)
			cmd.SetArgs(c.args)
			err := cmd.Execute()
			var ece localnet.ExitCodeError
			if !errors.As(err, &ece) || int(ece) != localnet.ExitUserError {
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

func TestDown_JSONProgressStreamsSteps(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedDownInstance(t, "p2json", registry.StatusRunning)
	installStopper(t, func(context.Context, *registry.State) error { return nil })

	cmd := buildDown()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"p2json", "--progress", "json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("down: %v\n%s", err, errBuf.String())
	}

	var got []string
	sc := bufio.NewScanner(&out)
	for sc.Scan() {
		var ev types.ProgressEvent
		dec := json.NewDecoder(bytes.NewReader(sc.Bytes()))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&ev); err != nil {
			t.Fatalf("stdout line is not a ProgressEvent: %v\n%s", err, sc.Text())
		}
		if ev.Operation != types.OperationDown || ev.Instance != "p2json" {
			t.Errorf("envelope = %+v", ev)
		}
		if ev.Kind != types.ProgressOutput {
			got = append(got, string(ev.Kind)+":"+ev.Step)
		}
	}
	want := []string{
		"step.started:preflight",
		"step.finished:preflight",
		"step.started:stop_services",
		"step.finished:stop_services",
		"done:",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("events = %v, want %v", got, want)
	}
}

func TestDown_JSONProgressReportsFailure(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedDownInstance(t, "p2fail", registry.StatusRunning)
	installStopper(t, func(context.Context, *registry.State) error { return errors.New("compose exploded") })

	var out bytes.Buffer
	prog := localnet.NewJSONProgress(types.OperationDown, "p2fail", &out)
	if code := RunDownWithProgress(context.Background(), prog, DownOptions{Name: "p2fail"}); code != localnet.ExitRuntimeFailure {
		t.Fatalf("code = %d", code)
	}
	var last types.ProgressEvent
	sc := bufio.NewScanner(&out)
	for sc.Scan() {
		var ev types.ProgressEvent
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Kind != types.ProgressOutput {
			last = ev
		}
	}
	if last.Kind != types.ProgressStepFailed || last.Step != string(localnet.StepStopServices) || last.Cause != "compose exploded" {
		t.Errorf("last structured event = %+v", last)
	}
}
