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
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
)

func registryDeps() Deps {
	return Deps{
		RestoreState: func(name string, restore func(startLoad func() error) (*registry.State, *snapshotfile.ConfigFiles, error)) error {
			release, err := registry.Lock(name)
			if err != nil {
				return err
			}
			defer release()
			state, _, err := restore(func() error {
				prior, err := registry.Read(name)
				if err != nil {
					return err
				}
				prior.RestorePending = true
				return registry.Write(prior)
			})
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
		restoreState func(string, func(func() error) (*registry.State, *snapshotfile.ConfigFiles, error)) error
		wantCode     int
		wantStderr   string
	}{
		{
			name: "instance busy",
			restoreState: func(string, func(func() error) (*registry.State, *snapshotfile.ConfigFiles, error)) error {
				return errors.New(`instance "demo" is busy`)
			},
			wantCode:   exitcode.ExitUserError,
			wantStderr: "instance \"demo\" is busy\n",
		},
		{
			name: "register fails",
			restoreState: func(_ string, restore func(func() error) (*registry.State, *snapshotfile.ConfigFiles, error)) error {
				if _, _, err := restore(func() error { return nil }); err != nil {
					return err
				}
				return errors.New("disk full")
			},
			wantCode:   exitcode.ExitRuntimeFailure,
			wantStderr: "register restored instance: disk full. " + deletedAndPending,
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
