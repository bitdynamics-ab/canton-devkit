package darops

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin"
	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc"
)

const bankDAR = "main-bank"

type fakePackages struct {
	adminproto.PackageServiceClient
	connected []ledger.ConnectedSynchronizer
	refuseOn  string
	listed    []*adminproto.DarDescription
	calls     []string
}

func (f *fakePackages) answer(call string, synchronizerID *string) error {
	on := ""
	if synchronizerID != nil {
		on = *synchronizerID
	}
	f.calls = append(f.calls, call+"@"+on)
	switch {
	case on == "" && len(f.connected) > 1:
		return errors.New(cannotPickSynchronizer + "(9,0): the request names no synchronizer")
	case on != "" && on == f.refuseOn:
		return errors.New("topology refused")
	}
	return nil
}

func (f *fakePackages) ListDars(context.Context, *adminproto.ListDarsRequest, ...grpc.CallOption) (*adminproto.ListDarsResponse, error) {
	return &adminproto.ListDarsResponse{Dars: f.listed}, nil
}

func (f *fakePackages) UploadDar(_ context.Context, req *adminproto.UploadDarRequest, _ ...grpc.CallOption) (*adminproto.UploadDarResponse, error) {
	if !req.GetVetAllPackages() {
		f.calls = append(f.calls, "upload without vetting")
	} else if err := f.answer("upload", req.SynchronizerId); err != nil {
		return nil, err
	}
	f.listed = append(f.listed, &adminproto.DarDescription{Main: bankDAR, Name: "bank", Version: "1.0.0"})
	return &adminproto.UploadDarResponse{DarIds: []string{bankDAR}}, nil
}

func (f *fakePackages) ValidateDar(_ context.Context, req *adminproto.ValidateDarRequest, _ ...grpc.CallOption) (*adminproto.ValidateDarResponse, error) {
	return &adminproto.ValidateDarResponse{MainPackageId: bankDAR}, f.answer("validate", req.SynchronizerId)
}

func (f *fakePackages) VetDar(_ context.Context, req *adminproto.VetDarRequest, _ ...grpc.CallOption) (*adminproto.VetDarResponse, error) {
	return &adminproto.VetDarResponse{}, f.answer("vet "+req.GetMainPackageId(), req.SynchronizerId)
}

func (f *fakePackages) UnvetDar(_ context.Context, req *adminproto.UnvetDarRequest, _ ...grpc.CallOption) (*adminproto.UnvetDarResponse, error) {
	return &adminproto.UnvetDarResponse{}, f.answer("unvet "+req.GetMainPackageId(), req.SynchronizerId)
}

func (f *fakePackages) synchronizers(context.Context) ([]ledger.ConnectedSynchronizer, error) {
	return f.connected, nil
}

func onlyGlobal() []ledger.ConnectedSynchronizer {
	return []ledger.ConnectedSynchronizer{{Alias: "global", ID: "global::1"}}
}

func globalAndPrivate() []ledger.ConnectedSynchronizer {
	return append(onlyGlobal(), ledger.ConnectedSynchronizer{Alias: "settlement", ID: "settlement::1"})
}

func operations() map[string]func(*fakePackages, Synchronizers) error {
	ctx := context.Background()
	return map[string]func(*fakePackages, Synchronizers) error{
		"upload": func(f *fakePackages, on Synchronizers) error {
			_, err := Upload(ctx, f, &adminproto.UploadDarRequest{VetAllPackages: true}, on)
			return err
		},
		"validate": func(f *fakePackages, on Synchronizers) error {
			_, err := Validate(ctx, f, &adminproto.ValidateDarRequest{}, on)
			return err
		},
		"vet":   func(f *fakePackages, on Synchronizers) error { return Vet(ctx, f, bankDAR, on) },
		"unvet": func(f *fakePackages, on Synchronizers) error { return Unvet(ctx, f, bankDAR, on) },
	}
}

func TestPackageOperationsCoverEverySynchronizer(t *testing.T) {
	several := map[string][]string{
		"upload":   {"upload@global::1", "vet main-bank@settlement::1"},
		"validate": {"validate@global::1", "validate@settlement::1"},
		"vet":      {"vet main-bank@global::1", "vet main-bank@settlement::1"},
		"unvet":    {"unvet main-bank@global::1", "unvet main-bank@settlement::1"},
	}
	for name, run := range operations() {
		t.Run(name, func(t *testing.T) {
			f := &fakePackages{connected: globalAndPrivate()}
			if err := run(f, f.synchronizers); err != nil || !slices.Equal(f.calls, several[name]) {
				t.Errorf("on two synchronizers: %v, %v", f.calls, err)
			}
			f = &fakePackages{connected: onlyGlobal()}
			if err := run(f, f.synchronizers); err != nil || len(f.calls) != 1 || !strings.HasSuffix(f.calls[0], "@") {
				t.Errorf("the only synchronizer is left to the participant: %v, %v", f.calls, err)
			}
			f = &fakePackages{connected: globalAndPrivate(), refuseOn: "global::1"}
			err := run(f, f.synchronizers)
			if err == nil || err.Error() != "on global: topology refused" || !strings.HasSuffix(f.calls[len(f.calls)-1], "@settlement::1") {
				t.Errorf("after a refusal on global: %v, %v", f.calls, err)
			}
		})
	}
}

func TestPackageOperationsNeedNoLookupOfASingleSynchronizer(t *testing.T) {
	unknown := func(context.Context) ([]ledger.ConnectedSynchronizer, error) {
		return nil, errors.New("the Ledger API is down")
	}
	for name, run := range operations() {
		t.Run(name, func(t *testing.T) {
			if err := run(&fakePackages{connected: onlyGlobal()}, unknown); err != nil {
				t.Errorf("on one synchronizer: %v", err)
			}
			err := run(&fakePackages{connected: globalAndPrivate()}, unknown)
			if err == nil || !strings.Contains(err.Error(), cannotPickSynchronizer) || !strings.Contains(err.Error(), "the Ledger API is down") {
				t.Errorf("on two synchronizers: %v", err)
			}
		})
	}
}

func TestUploadKeepsTheIDsWhenAVettingFails(t *testing.T) {
	f := &fakePackages{connected: globalAndPrivate(), refuseOn: "settlement::1"}
	ids, err := Upload(context.Background(), f, &adminproto.UploadDarRequest{VetAllPackages: true}, f.synchronizers)
	if err == nil || err.Error() != "on settlement: topology refused" || !slices.Equal(ids, []string{bankDAR}) {
		t.Errorf("Upload = %v, %v", ids, err)
	}
}

func TestUploadWithoutVettingNamesNoSynchronizer(t *testing.T) {
	f := &fakePackages{connected: globalAndPrivate()}
	ids, err := Upload(context.Background(), f, &adminproto.UploadDarRequest{}, f.synchronizers)
	if err != nil || !slices.Equal(ids, []string{bankDAR}) || !slices.Equal(f.calls, []string{"upload without vetting"}) {
		t.Errorf("Upload = %v, %v after %v", ids, err, f.calls)
	}
}

type fakeLedger struct {
	lapiv2.UnimplementedStateServiceServer
	adminv2.UnimplementedPartyManagementServiceServer
	connected []ledger.ConnectedSynchronizer
}

func (l *fakeLedger) GetParticipantId(context.Context, *adminv2.GetParticipantIdRequest) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: "participant::1"}, nil
}

func (l *fakeLedger) GetConnectedSynchronizers(context.Context, *lapiv2.GetConnectedSynchronizersRequest) (*lapiv2.GetConnectedSynchronizersResponse, error) {
	resp := &lapiv2.GetConnectedSynchronizersResponse{}
	for _, s := range l.connected {
		resp.ConnectedSynchronizers = append(resp.ConnectedSynchronizers,
			&lapiv2.GetConnectedSynchronizersResponse_ConnectedSynchronizer{SynchronizerAlias: s.Alias, SynchronizerId: s.ID})
	}
	return resp, nil
}

func stateWithLedger(t *testing.T, connected []ledger.ConnectedSynchronizer) *registry.State {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	fake := &fakeLedger{connected: connected}
	lapiv2.RegisterStateServiceServer(srv, fake)
	adminv2.RegisterPartyManagementServiceServer(srv, fake)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	st := stateWith("app-provider")
	st.Ports[registry.ParticipantPortKey(registry.PortLedger, "app-provider")] = lis.Addr().(*net.TCPAddr).Port
	return st
}

func TestSynchronizersOf(t *testing.T) {
	st := stateWithLedger(t, globalAndPrivate())
	got, err := SynchronizersOf(st, "app-provider", "")(context.Background())
	if err != nil || !slices.Equal(got, globalAndPrivate()) {
		t.Errorf("synchronizers = %v, %v", got, err)
	}
	if _, err := SynchronizersOf(stateWith("app-user"), "app-user", "")(context.Background()); err == nil || !strings.Contains(err.Error(), "Ledger API port of app-user") {
		t.Errorf("without a Ledger API port: %v", err)
	}
	if _, err := SynchronizersOf(st, "bank", "")(context.Background()); err == nil {
		t.Error("an unknown participant has synchronizers")
	}
}

func TestEnsureVetted_VetsOnTheGlobalSynchronizer(t *testing.T) {
	for name, tc := range map[string]struct {
		connected []ledger.ConnectedSynchronizer
		want      string
	}{
		"one synchronizer":  {onlyGlobal(), "upload@"},
		"two synchronizers": {globalAndPrivate(), "upload@global::1"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakePackages{connected: tc.connected}
			dial := func(context.Context, admin.Config) (PackageAdmin, func() error, error) { return f, noopClose, nil }
			_, err := EnsureVetted(context.Background(), dial, VetRequest{
				State: stateWithLedger(t, tc.connected),
				Roles: []string{"app-provider"},
				DARs:  []DARRef{{Name: "bank", Version: "1.0.0"}},
				Load:  func(DARRef) ([]byte, error) { return []byte("dar"), nil },
			})
			if err != nil || !slices.Equal(f.calls, []string{tc.want}) {
				t.Errorf("calls %v, %v", f.calls, err)
			}
		})
	}
}
