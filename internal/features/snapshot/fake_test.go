package snapshot

import (
	"cmp"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

func installFake(t *testing.T, fa *fakeArchiver) {
	t.Helper()
	prev := archiver
	archiver = fa
	t.Cleanup(func() { archiver = prev })
	installParticipants(t, plainParticipants())
}

type fakeParticipant struct {
	id            string
	synchronizers []ledger.ConnectedSynchronizer
	err           error
	opened        int
}

func (p *fakeParticipant) GetParticipantId(context.Context) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: p.id}, p.err
}

func (p *fakeParticipant) ConnectedSynchronizersAll(context.Context) ([]ledger.ConnectedSynchronizer, error) {
	return p.synchronizers, nil
}

func installParticipants(t *testing.T, ps map[string]*fakeParticipant) {
	t.Helper()
	prev := dialLedger
	dialLedger = func(_ context.Context, _ *registry.State, name string) (darops.LedgerReader, func() error, error) {
		p, ok := ps[name]
		if !ok {
			return nil, nil, errors.New("no participant " + name)
		}
		p.opened++
		return p, func() error { return nil }, nil
	}
	t.Cleanup(func() { dialLedger = prev })
}

func plainParticipants(extra ...ledger.ConnectedSynchronizer) map[string]*fakeParticipant {
	connected := append([]ledger.ConnectedSynchronizer{{Alias: "global", ID: "global-domain::1220aa"}}, extra...)
	return map[string]*fakeParticipant{
		"app-provider": {id: "participant::1220p", synchronizers: connected},
		"app-user":     {id: "participant::1220u", synchronizers: connected},
		"sv":           {id: "sv::1220s", synchronizers: connected[:1]},
	}
}

type fakeArchiver struct {
	Image, User    string
	Dump           []byte
	DumpErr        error
	DBCount        int
	Running        bool
	RunningErr     error
	CheckedProject string
	Available      uint64
	RestoreErr     error
	OnLoad         func()
	LoadErr        error
	Restored       []byte
	RestoredVolume string
	RestoredMount  string
	Quiesced       bool
	OnQuiesce      func()
	Resumed        bool
	Interrupt      func()
	InterruptCount func()
}

func untilInterrupted(ctx context.Context, interrupt func()) error {
	if interrupt == nil {
		return nil
	}
	interrupt()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(10 * time.Second):
		return errors.New("nothing ended the operation")
	}
}

func (f *fakeArchiver) Quiesce(context.Context, string, string) (func(), error) {
	f.Quiesced = true
	if f.OnQuiesce != nil {
		f.OnQuiesce()
	}
	return func() { f.Resumed = true }, nil
}

func (f *fakeArchiver) ResolvePostgres(_ context.Context, project string) (snapshotfile.Postgres, error) {
	user := f.User
	if user == "" {
		user = "cnadmin"
	}
	image := f.Image
	if image == "" {
		image = "postgres:14"
	}
	return snapshotfile.Postgres{Container: project + "-postgres", User: user, Image: image,
		VolumeSuffix: "postgres", DataMount: snapshotfile.DataMountFor(image)}, nil
}

func (f *fakeArchiver) AnyContainerRunning(_ context.Context, project string) (bool, error) {
	f.CheckedProject = project
	return f.Running, f.RunningErr
}

func (f *fakeArchiver) DumpAll(ctx context.Context, _, _ string, w io.Writer) error {
	if err := untilInterrupted(ctx, f.Interrupt); err != nil {
		return err
	}
	if f.DumpErr != nil {
		return f.DumpErr
	}
	body := f.Dump
	if body == nil {
		body = []byte("-- pg_dumpall\n")
	}
	_, err := w.Write(body)
	return err
}

func (f *fakeArchiver) CountDatabases(ctx context.Context, _, _ string) int {
	if untilInterrupted(ctx, f.InterruptCount) != nil {
		return 0
	}
	return f.DBCount
}

func (f *fakeArchiver) RestoreInto(ctx context.Context, _, volume, dataMount, _ string, r io.Reader) error {
	if f.RestoreErr != nil {
		return f.RestoreErr
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if f.OnLoad != nil {
		f.OnLoad()
	}
	if err := untilInterrupted(ctx, f.Interrupt); err != nil {
		return err
	}
	if f.LoadErr != nil {
		return f.LoadErr
	}
	f.Restored = b
	f.RestoredVolume = volume
	f.RestoredMount = dataMount
	return nil
}

func (f *fakeArchiver) VolumeStorageAvailableBytes(context.Context) (uint64, error) {
	return cmp.Or(f.Available, 1<<50), nil
}
