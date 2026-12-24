package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestTheRestoreContainerGoesBeforeTheDatabaseIsUsed(t *testing.T) {
	const loader = "dpm-restore-pg-canton-demo_postgres"
	var calls []string
	record := func(call string) error {
		calls = append(calls, call)
		return nil
	}
	commands := map[string]func(t *testing.T, errw io.Writer) int{
		"up": func(t *testing.T, errw io.Writer) int {
			opts := testUpOptions(t, "demo", &composeRunnerStub{onUp: func() { _ = record("compose") }})
			opts.Version = "0.10.6"
			rec := &upRecorder{}
			code := RunUp(context.Background(), rec, opts)
			_, _ = io.WriteString(errw, rec.cause)
			return code
		},
		"start": func(t *testing.T, errw io.Writer) int {
			return RunStart(context.Background(), &warnRecorder{}, io.Discard, errw, &StartOptions{
				Name: "demo", SkipWait: true,
				listContainers: func(context.Context, string) ([]containers.Info, error) {
					return []containers.Info{{Service: "postgres", State: "exited"}}, nil
				},
				NewRunner: fakeStarter(starterFn{start: func(context.Context) error { return record("compose") }}),
			})
		},
		"restart": func(t *testing.T, errw io.Writer) int {
			return RunRestart(context.Background(), io.Discard, errw, &RestartOptions{
				Name: "demo", SkipWait: true,
				NewRunner: func(string, []string, []string, []string, string, io.Writer) composeRestarter {
					return restarterFn{restart: func(context.Context, ...string) error { return record("compose") }}
				},
			})
		},
		"remove": func(t *testing.T, errw io.Writer) int {
			return RunRemove(context.Background(), io.Discard, errw, &RemoveOptions{
				Name: "demo",
				NewRunner: func(string, []string, []string, []string, string, io.Writer) composeDowner {
					return downerFn(func(context.Context) error { return record("compose") })
				},
			})
		},
	}
	for name, run := range commands {
		for _, stuck := range []bool{false, true} {
			t.Run(name+map[bool]string{true: " when it cannot be removed"}[stuck], func(t *testing.T) {
				isolateWithoutDocker(t)
				stubProjectContainers(t)
				seedInstanceStatus(t, "demo", registry.StatusStopped)
				calls = nil
				prev := removeLoaders
				t.Cleanup(func() { removeLoaders = prev })
				removeLoaders = func(_ context.Context, project string) ([]string, error) {
					_ = record("remove loaders of " + project)
					if stuck {
						return []string{loader}, errors.New("remove " + loader + ": device busy")
					}
					return nil, nil
				}
				var errw bytes.Buffer
				code := run(t, &errw)
				got := strings.Join(calls, ", ")
				if !stuck {
					if code != exitcode.ExitSuccess || got != "remove loaders of canton-demo, compose" {
						t.Errorf("code = %d, calls = %s, stderr = %s", code, got, errw.String())
					}
					return
				}
				if code != exitcode.ExitRuntimeFailure || got != "remove loaders of canton-demo" || !strings.Contains(errw.String(), loader) {
					t.Errorf("code = %d, calls = %s, stderr = %s", code, got, errw.String())
				}
				if readState(t, "demo").Status != registry.StatusStopped {
					t.Error("the record changed")
				}
			})
		}
	}
}
