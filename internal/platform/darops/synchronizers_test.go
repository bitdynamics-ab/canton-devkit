package darops

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	adminproto "github.com/digital-asset/dazl-client/v8/go/api/com/digitalasset/canton/admin/participant/v30"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakePackages struct {
	adminproto.PackageServiceClient
	connected int
	refuse    map[string]error
	stored    []*adminproto.DarDescription
	calls     []string
}

func (f *fakePackages) ListDars(context.Context, *adminproto.ListDarsRequest, ...grpc.CallOption) (*adminproto.ListDarsResponse, error) {
	return &adminproto.ListDarsResponse{Dars: f.stored}, nil
}

func (f *fakePackages) answer(method, main string, synchronizerID *string) error {
	on := "-"
	if synchronizerID != nil {
		on = *synchronizerID
	}
	f.calls = append(f.calls, strings.TrimSpace(method+" "+main)+" "+on)
	if synchronizerID == nil && f.connected > 1 && method != "store" {
		return status.Error(codes.FailedPrecondition, needsSynchronizerCode)
	}
	return f.refuse[on]
}

func (f *fakePackages) UploadDar(_ context.Context, in *adminproto.UploadDarRequest, _ ...grpc.CallOption) (*adminproto.UploadDarResponse, error) {
	method := "store"
	if in.GetVetAllPackages() {
		method = "upload"
	}
	if err := f.answer(method, "", in.SynchronizerId); err != nil {
		return nil, err
	}
	return &adminproto.UploadDarResponse{DarIds: []string{"a", "b"}}, nil
}

func (f *fakePackages) ValidateDar(_ context.Context, in *adminproto.ValidateDarRequest, _ ...grpc.CallOption) (*adminproto.ValidateDarResponse, error) {
	if err := f.answer("validate", "", in.SynchronizerId); err != nil {
		return nil, err
	}
	return &adminproto.ValidateDarResponse{MainPackageId: "a"}, nil
}

func (f *fakePackages) VetDar(_ context.Context, in *adminproto.VetDarRequest, _ ...grpc.CallOption) (*adminproto.VetDarResponse, error) {
	return &adminproto.VetDarResponse{}, f.answer("vet", in.GetMainPackageId(), in.SynchronizerId)
}

func (f *fakePackages) UnvetDar(_ context.Context, in *adminproto.UnvetDarRequest, _ ...grpc.CallOption) (*adminproto.UnvetDarResponse, error) {
	return &adminproto.UnvetDarResponse{}, f.answer("unvet", in.GetMainPackageId(), in.SynchronizerId)
}

func on(ids ...string) Synchronizers {
	return func(context.Context) ([]Synchronizer, error) {
		var out []Synchronizer
		for _, id := range ids {
			out = append(out, Synchronizer{Alias: id + "-alias", ID: id})
		}
		return out, nil
	}
}

func unreadable(context.Context) ([]Synchronizer, error) {
	return nil, errors.New("the ledger is down")
}

func TestSynchronizers_EveryCallCoversEachOne(t *testing.T) {
	ctx := context.Background()
	calls := map[string]func(*fakePackages, Synchronizers) error{
		"upload": func(f *fakePackages, on Synchronizers) error {
			ids, err := Upload(ctx, f, &adminproto.UploadDarRequest{VetAllPackages: true}, on)
			if err == nil && !slices.Equal(ids, []string{"a", "b"}) {
				t.Errorf("ids = %v", ids)
			}
			return err
		},
		"store": func(f *fakePackages, on Synchronizers) error {
			_, err := Upload(ctx, f, &adminproto.UploadDarRequest{}, on)
			return err
		},
		"validate": func(f *fakePackages, on Synchronizers) error {
			id, err := Validate(ctx, f, &adminproto.ValidateDarRequest{}, on)
			if err == nil && id != "a" {
				t.Errorf("main = %q", id)
			}
			return err
		},
		"vet":   func(f *fakePackages, on Synchronizers) error { return Vet(ctx, f, "a", on) },
		"unvet": func(f *fakePackages, on Synchronizers) error { return Unvet(ctx, f, "a", on) },
	}
	for name, want := range map[string]struct{ one, two []string }{
		"upload":   {[]string{"upload -"}, []string{"upload s1", "vet a s2", "vet b s2"}},
		"store":    {[]string{"store -"}, []string{"store -"}},
		"validate": {[]string{"validate -"}, []string{"validate s1", "validate s2"}},
		"vet":      {[]string{"vet a -"}, []string{"vet a s1", "vet a s2"}},
		"unvet":    {[]string{"unvet a -"}, []string{"unvet a s1", "unvet a s2"}},
	} {
		one, two := &fakePackages{connected: 1}, &fakePackages{connected: 2}
		if err := calls[name](one, on("s1")); err != nil || !slices.Equal(one.calls, want.one) {
			t.Errorf("%s with one synchronizer: %v, %v", name, one.calls, err)
		}
		if err := calls[name](two, on("s1", "s2")); err != nil || !slices.Equal(two.calls, want.two) {
			t.Errorf("%s with two synchronizers: %v, %v", name, two.calls, err)
		}
	}
}

func TestSynchronizers_WhenTheyCannotBeRead(t *testing.T) {
	ctx := context.Background()
	one := &fakePackages{connected: 1}
	if err := Unvet(ctx, one, "a", unreadable); err != nil {
		t.Errorf("one synchronizer: %v", err)
	}
	two := &fakePackages{connected: 2}
	err := Unvet(ctx, two, "a", unreadable)
	if err == nil || !strings.Contains(err.Error(), needsSynchronizerCode) || !strings.Contains(err.Error(), "the ledger is down") {
		t.Errorf("two synchronizers: %v", err)
	}
	other := &fakePackages{connected: 1, refuse: map[string]error{"-": errors.New("no such DAR")}}
	if err := Unvet(ctx, other, "a", unreadable); err == nil || err.Error() != "no such DAR" {
		t.Errorf("another error: %v", err)
	}
}

func TestSynchronizers_OneFailureDoesNotHideTheRest(t *testing.T) {
	ctx := context.Background()
	refused := errors.New("refused")
	f := &fakePackages{connected: 2, refuse: map[string]error{"s1": refused}}
	if err := Vet(ctx, f, "a", on("s1", "s2")); !errors.Is(err, refused) || err.Error() != "on s1-alias: refused" || len(f.calls) != 2 {
		t.Errorf("vet: %v, %v", f.calls, err)
	}
	f = &fakePackages{connected: 2, refuse: map[string]error{"s2": refused}}
	ids, err := Upload(ctx, f, &adminproto.UploadDarRequest{VetAllPackages: true}, on("s1", "s2"))
	if !errors.Is(err, refused) || !slices.Equal(ids, []string{"a", "b"}) {
		t.Errorf("upload: %v, %v", ids, err)
	}
}

func TestUpload_TriesEveryDAROnEverySynchronizer(t *testing.T) {
	refused := errors.New("refused")
	f := &fakePackages{connected: 2, refuse: map[string]error{"s2": refused}}
	req := &adminproto.UploadDarRequest{VetAllPackages: true}
	if _, err := Upload(context.Background(), f, req, on("s1", "s2")); !errors.Is(err, refused) || !slices.Equal(f.calls, []string{"upload s1", "vet a s2", "vet b s2"}) {
		t.Errorf("%v, %v", f.calls, err)
	}
	if req.SynchronizerId != nil {
		t.Error("the request of the caller was changed")
	}
}

type fakeLedger struct {
	lapiv2.UnimplementedStateServiceServer
	adminv2.UnimplementedPartyManagementServiceServer
	connected []string
	reads     int
}

func (l *fakeLedger) GetParticipantId(context.Context, *adminv2.GetParticipantIdRequest) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: "participant::1"}, nil
}

func (l *fakeLedger) GetConnectedSynchronizers(_ context.Context, req *lapiv2.GetConnectedSynchronizersRequest) (*lapiv2.GetConnectedSynchronizersResponse, error) {
	l.reads++
	out := &lapiv2.GetConnectedSynchronizersResponse{}
	if req.GetParticipantId() == "participant::1" {
		for _, id := range l.connected {
			out.ConnectedSynchronizers = append(out.ConnectedSynchronizers, &lapiv2.GetConnectedSynchronizersResponse_ConnectedSynchronizer{SynchronizerAlias: id + "-alias", SynchronizerId: id})
		}
	}
	return out, nil
}

func stateWithLedger(t *testing.T, connected ...string) (*registry.State, *fakeLedger) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := &fakeLedger{connected: connected}
	srv := grpc.NewServer()
	lapiv2.RegisterStateServiceServer(srv, l)
	adminv2.RegisterPartyManagementServiceServer(srv, l)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	s := stateWith("app-user")
	s.Ports["participant_ledger_app-user"] = lis.Addr().(*net.TCPAddr).Port
	return s, l
}

func TestSynchronizersOf(t *testing.T) {
	ctx := context.Background()
	s, _ := stateWithLedger(t, "s1", "s2")
	got, err := SynchronizersOf(s, "app-user", "")(ctx)
	if want := []Synchronizer{{"s1-alias", "s1"}, {"s2-alias", "s2"}}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	if _, err := SynchronizersOf(stateWith("app-user"), "app-user", "")(ctx); err == nil || !strings.Contains(err.Error(), "the ledger port of app-user is not recorded") {
		t.Errorf("no port: %v", err)
	}
	if _, err := SynchronizersOf(s, "ghost", "")(ctx); err == nil {
		t.Error("an unknown validator was accepted")
	}
}

func TestSynchronizersOf_GivesUpOnALedgerThatDoesNotAnswer(t *testing.T) {
	limit := synchronizersTimeout
	t.Cleanup(func() { synchronizersTimeout = limit })
	synchronizersTimeout = 50 * time.Millisecond
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = silent.Close() })
	s := stateWith("app-user")
	s.Ports["participant_ledger_app-user"] = silent.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := SynchronizersOf(s, "app-user", "")(ctx); status.Code(err) != codes.DeadlineExceeded || ctx.Err() != nil {
		t.Errorf("err = %v, the caller's time is up: %v", err, ctx.Err())
	}
}

func TestEnsureVetted_FinishesWhatAnEarlierRunLeft(t *testing.T) {
	stored := []*adminproto.DarDescription{{Main: "a", Name: "x", Version: "1"}, {Main: "b", Name: "y", Version: "1"}}
	for name, tc := range map[string]struct {
		connected []string
		refuse    map[string]error
		noPort    bool
		calls     []string
		fails     bool
	}{
		"one synchronizer":        {[]string{"s1"}, nil, false, nil, false},
		"two synchronizers":       {[]string{"s1", "s2"}, nil, false, []string{"vet a s1", "vet a s2", "vet b s1", "vet b s2"}, false},
		"one still refuses":       {[]string{"s1", "s2"}, map[string]error{"s2": errors.New("refused")}, false, []string{"vet a s1", "vet a s2"}, true},
		"not connected":           {nil, map[string]error{"-": errors.New("not connected")}, false, []string{"vet a -"}, true},
		"cannot be read, one":     {[]string{"s1"}, nil, true, []string{"vet a -", "vet b -"}, false},
		"cannot be read, several": {[]string{"s1", "s2"}, nil, true, []string{"vet a -"}, true},
	} {
		s, ledger := stateWithLedger(t, tc.connected...)
		reads := 1
		if tc.noPort {
			delete(s.Ports, "participant_ledger_app-user")
			reads = 0
		}
		f := &fakePackages{connected: len(tc.connected), stored: stored, refuse: tc.refuse}
		dial := func(context.Context, admin.Config) (PackageAdmin, func() error, error) {
			return f, func() error { return nil }, nil
		}
		_, err := EnsureVetted(context.Background(), dial, VetRequest{State: s, Roles: []string{"app-user"}, DARs: []DARRef{{"x", "1"}, {"y", "1"}}})
		if (err != nil) != tc.fails || !slices.Equal(f.calls, tc.calls) || ledger.reads != reads {
			t.Errorf("%s: %v, %v, read the synchronizers %d times", name, f.calls, err, ledger.reads)
		}
	}
}
