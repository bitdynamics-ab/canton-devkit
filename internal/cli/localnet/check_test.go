package localnet

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
)

func TestCheck_PassesFlagsThrough(t *testing.T) {
	var got localnet.CheckOptions
	prev := runCheckFn
	t.Cleanup(func() { runCheckFn = prev })
	runCheckFn = func(_ context.Context, _, _ io.Writer, o localnet.CheckOptions) int {
		got = o
		return localnet.ExitCheckFailed
	}
	cmd := buildCheck()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"lab", "--format", "json", "--only", "participant.alpha,ui.*", "--skip", "ui.sv_ui", "--wait", "2m", "--strict"})
	err := cmd.Execute()
	var exit localnet.ExitCodeError
	if !errors.As(err, &exit) || int(exit) != localnet.ExitCheckFailed {
		t.Fatalf("err = %v, want exit 5", err)
	}
	if got.Name != "lab" || got.Format != "json" || got.Wait != 2*time.Minute || !got.Strict ||
		!slices.Equal(got.Only, []string{"participant.alpha", "ui.*"}) || !slices.Equal(got.Skip, []string{"ui.sv_ui"}) {
		t.Fatalf("options %+v", got)
	}
}

func TestCheck_RefusesBadFlags(t *testing.T) {
	prev := runCheckFn
	t.Cleanup(func() { runCheckFn = prev })
	runCheckFn = func(context.Context, io.Writer, io.Writer, localnet.CheckOptions) int {
		t.Fatal("must not run")
		return 0
	}
	for args, want := range map[string]string{
		"lab --format junit": "--format must be one of table,json",
		"lab --wait -1s":     "--wait must not be negative",
		"lab --name other":   "not both",
		"Bad_Name":           "",
	} {
		cmd := buildCheck()
		var errw bytes.Buffer
		cmd.SetOut(io.Discard)
		cmd.SetErr(&errw)
		cmd.SetArgs(strings.Fields(args))
		err := cmd.Execute()
		var exit localnet.ExitCodeError
		if !errors.As(err, &exit) || int(exit) != localnet.ExitUserError || !strings.Contains(errw.String(), want) {
			t.Errorf("%s: err %v, stderr %q", args, err, errw.String())
		}
	}
}
