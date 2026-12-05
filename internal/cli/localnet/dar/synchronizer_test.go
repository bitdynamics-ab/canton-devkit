package dar

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"github.com/spf13/cobra"
)

func TestDARWritersTakeARepeatableSynchronizer(t *testing.T) {
	for name, cmd := range map[string]*cobra.Command{
		"upload":       buildUpload(),
		"build-upload": buildBuildUpload(false),
		"watch":        buildWatch(),
		"remove":       buildRemove(),
		"vet":          buildVet(),
	} {
		if err := cmd.ParseFlags([]string{"--synchronizer", "global", "--synchronizer", "app-synchronizer"}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := cmd.Flags().GetStringSlice("synchronizer")
		if err != nil || !reflect.DeepEqual(got, []string{"global", "app-synchronizer"}) {
			t.Errorf("%s: synchronizer = %v, %v", name, got, err)
		}
	}
}

func TestPrintUploaded(t *testing.T) {
	var out bytes.Buffer
	printUploaded(&out, "  ", "app-provider", darops.UploadResult{DarIDs: []string{"abc"}})
	printUploaded(&out, "", "app-provider", darops.UploadResult{DarIDs: []string{"def"}, Synchronizers: []string{"global", "app-synchronizer"}})
	want := "  uploaded: abc\n" +
		"uploaded def on app-provider@global\n" +
		"uploaded def on app-provider@app-synchronizer\n"
	if out.String() != want {
		t.Errorf("output =\n%s\nwant\n%s", out.String(), want)
	}
}

func TestAdminHostTakesSynchronizerIDsAsGiven(t *testing.T) {
	conn := connectFlags{AdminHost: "localhost:3902", Role: "app-provider"}
	want := []ledger.ConnectedSynchronizer{{Alias: "global-domain::1220a", ID: "global-domain::1220a"}}
	got, err := conn.uploadTargets(context.Background(), []string{"global-domain::1220a"})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("upload targets = %v, %v", got, err)
	}
	if conn.participantLabel() != "localhost:3902" {
		t.Errorf("label = %q", conn.participantLabel())
	}
	if got, _ := conn.uploadTargets(context.Background(), nil); len(got) != 0 {
		t.Errorf("no refs = %v", got)
	}
}

func TestPrintVettingChanges(t *testing.T) {
	changed := []types.DARVettingChange{{
		Synchronizer: "app-synchronizer",
		Added:        []types.DARPackageRef{{PackageID: "a1", Name: "app", Version: "1.0.0"}, {PackageID: "d1", Name: "dep"}},
		Removed:      []types.DARPackageRef{{PackageID: "a0"}},
	}, {Synchronizer: "global"}}
	cases := []struct {
		req  darops.VettingRequest
		want string
	}{
		{darops.VettingRequest{Vet: true, DryRun: true}, "would vet abc on app-provider@app-synchronizer: +app 1.0.0, +dep, -a0\nabc is already vetted on app-provider@global\n"},
		{darops.VettingRequest{Vet: true}, "vetted abc on app-provider@app-synchronizer: +app 1.0.0, +dep, -a0\nabc is already vetted on app-provider@global\n"},
		{darops.VettingRequest{DryRun: true}, "would unvet abc on app-provider@app-synchronizer: +app 1.0.0, +dep, -a0\nabc is not vetted on app-provider@global\n"},
		{darops.VettingRequest{}, "unvetted abc on app-provider@app-synchronizer: +app 1.0.0, +dep, -a0\nabc is not vetted on app-provider@global\n"},
	}
	for _, tc := range cases {
		tc.req.Participant, tc.req.MainID = "app-provider", "abc"
		var out bytes.Buffer
		printVettingChanges(&out, tc.req, changed)
		if out.String() != tc.want {
			t.Errorf("%+v:\n%s\nwant\n%s", tc.req, out.String(), tc.want)
		}
	}
}

func TestLedgerOnlyFlagsNeedAnInstance(t *testing.T) {
	for name, args := range map[string][]string{
		"vet":                        {"abc", "--admin-host", "localhost:3902"},
		"vet without target":         {"abc"},
		"remove --dry-run on a host": {"abc", "--admin-host", "localhost:3902", "--dry-run"},
		"remove --dry-run --purge":   {"abc", "--instance", "demo", "--dry-run", "--purge"},
	} {
		cmd := buildVet()
		if strings.HasPrefix(name, "remove") {
			cmd = buildRemove()
		}
		var stderr bytes.Buffer
		cmd.SetErr(&stderr)
		cmd.SetArgs(args)
		err := cmd.Execute()
		if err == nil || !strings.Contains(stderr.String(), "--instance") {
			t.Errorf("%s: err %v stderr %q", name, err, stderr.String())
		}
	}
}

type cliVetter struct {
	connected []ledger.ConnectedSynchronizer
	vetted    map[string]bool
	updates   []ledger.VettingUpdate
}

func (v *cliVetter) GetParticipantId(context.Context) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: "participant::1220"}, nil
}

func (v *cliVetter) ConnectedSynchronizersAll(context.Context) ([]ledger.ConnectedSynchronizer, error) {
	return v.connected, nil
}

func (v *cliVetter) ListVettedPackages(context.Context, ledger.VettedPackagesFilter) ([]*lapiv2.VettedPackages, error) {
	return nil, nil
}

func (v *cliVetter) UpdateVettedPackages(_ context.Context, u ledger.VettingUpdate) (*adminv2.UpdateVettedPackagesResponse, error) {
	v.updates = append(v.updates, u)
	past := &lapiv2.VettedPackages{}
	if v.vetted[u.SynchronizerID] {
		past.Packages = []*lapiv2.VettedPackage{{PackageId: "abc", PackageName: "app", PackageVersion: "1.0.0"}}
	}
	if !u.DryRun {
		v.vetted[u.SynchronizerID] = false
	}
	return &adminv2.UpdateVettedPackagesResponse{PastVettedPackages: past, NewVettedPackages: &lapiv2.VettedPackages{}}, nil
}

func withVetInstance(t *testing.T, v *cliVetter) {
	t.Helper()
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	s := registry.NewState("ms", "0.10.4")
	s.Topology = &registry.Topology{
		DefaultParticipant: "app-provider",
		Participants: []registry.Participant{{
			Name:  "app-provider",
			Ports: map[string]int{registry.PortAdmin: 1},
		}},
	}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	prev := vetLedger
	vetLedger = func(context.Context, *registry.State, string) (darops.LedgerVetter, func() error, error) {
		return v, func() error { return nil }, nil
	}
	t.Cleanup(func() { vetLedger = prev })
}

func TestRemoveUnvetsThroughTheLedgerAPI(t *testing.T) {
	global := ledger.ConnectedSynchronizer{Alias: "global", ID: "global-domain::1220a"}
	app := ledger.ConnectedSynchronizer{Alias: "app-synchronizer", ID: "app-synchronizer::1220b"}
	v := &cliVetter{connected: []ledger.ConnectedSynchronizer{global, app}, vetted: map[string]bool{global.ID: true, app.ID: true}}
	withVetInstance(t, v)
	run := func(args ...string) (string, string, error) {
		cmd := buildRemove()
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetArgs(append([]string{"abc", "--instance", "ms"}, args...))
		err := cmd.Execute()
		return stdout.String(), stderr.String(), err
	}

	if _, stderr, err := run(); exitCode(err) != 1 || !strings.Contains(stderr, "connected to 2 synchronizers") || len(v.updates) != 0 {
		t.Fatalf("no synchronizer: %v %q %+v", err, stderr, v.updates)
	}
	stdout, _, err := run("--synchronizer", "app-synchronizer", "--dry-run")
	if err != nil || stdout != "would unvet abc on app-provider@app-synchronizer: -app 1.0.0\n" || !v.vetted[app.ID] {
		t.Fatalf("dry run: %v %q %v", err, stdout, v.vetted)
	}
	stdout, _, err = run("--synchronizer", "app-synchronizer")
	if err != nil || stdout != "unvetted abc on app-provider@app-synchronizer: -app 1.0.0\n" || v.vetted[app.ID] || !v.vetted[global.ID] {
		t.Fatalf("apply: %v %q %v", err, stdout, v.vetted)
	}
	for _, u := range v.updates {
		if !reflect.DeepEqual(u.Unvet, []string{"abc"}) || u.SynchronizerID != app.ID {
			t.Errorf("update = %+v", u)
		}
	}
}

func TestVetRejectsAnUnknownSynchronizerAsAUserError(t *testing.T) {
	v := &cliVetter{connected: []ledger.ConnectedSynchronizer{{Alias: "global", ID: "global-domain::1220a"}}}
	withVetInstance(t, v)
	cmd := buildVet()
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"abc", "--instance", "ms", "--synchronizer", "other"})
	if err := cmd.Execute(); exitCode(err) != 1 || !strings.Contains(stderr.String(), "unknown synchronizer") {
		t.Errorf("err %v stderr %q", err, stderr.String())
	}
}

func exitCode(err error) int {
	var exit localnet.ExitCodeError
	if errors.As(err, &exit) {
		return int(exit)
	}
	return -1
}
