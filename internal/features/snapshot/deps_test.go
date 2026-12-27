package snapshot

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func registryDeps() Deps {
	return Deps{
		LiveState: func(_ context.Context, name string) (*registry.State, error) { return registry.Read(name) },
		RestoreState: func(name string, restore func() (*registry.State, error)) error {
			release, err := registry.Lock(name)
			if err != nil {
				return err
			}
			defer release()
			state, err := restore()
			if err != nil {
				return err
			}
			return registry.Write(state)
		},
		JobActive: func(string) bool { return false },
	}
}

func TestRestore_ReportsLockAndRegisterFailures(t *testing.T) {
	cases := []struct {
		name         string
		restoreState func(string, func() (*registry.State, error)) error
		wantCode     int
		wantStderr   string
	}{
		{
			name: "instance busy",
			restoreState: func(string, func() (*registry.State, error)) error {
				return errors.New(`instance "demo" is busy`)
			},
			wantCode:   exitcode.ExitUserError,
			wantStderr: "instance \"demo\" is busy\n",
		},
		{
			name: "register fails",
			restoreState: func(_ string, restore func() (*registry.State, error)) error {
				if _, err := restore(); err != nil {
					return err
				}
				return errors.New("disk full")
			},
			wantCode:   exitcode.ExitRuntimeFailure,
			wantStderr: "register restored instance: disk full\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			seedInstance(t, "demo", "0.6.4", registry.StatusStopped)
			installFake(t, &fakeArchiver{})
			dst := filepath.Join(t.TempDir(), "a.tgz")
			dump := []byte("dump")
			writeArchive(t, dst, validHeader("demo", "0.6.4", dump), stateFor(t, "demo", "0.6.4"), dump)

			var out, errBuf bytes.Buffer
			code := runRestore(context.Background(), &out, &errBuf, Deps{RestoreState: tc.restoreState}, "demo", dst, false)
			if code != tc.wantCode {
				t.Fatalf("code=%d want %d; stderr=%q", code, tc.wantCode, errBuf.String())
			}
			if errBuf.String() != tc.wantStderr {
				t.Errorf("stderr=%q want %q", errBuf.String(), tc.wantStderr)
			}
			if strings.Contains(out.String(), "Restored database") {
				t.Errorf("reported success: %q", out.String())
			}
		})
	}
}
