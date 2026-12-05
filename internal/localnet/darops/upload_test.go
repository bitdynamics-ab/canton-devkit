package darops

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/canton/admin"
	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var (
	globalSync = ledger.ConnectedSynchronizer{Alias: "global", ID: "global-domain::1220a"}
	appSync    = ledger.ConnectedSynchronizer{Alias: "app-synchronizer", ID: "app-synchronizer::1220b"}
)

const testParticipantID = "participant::1220p"

type fakePackages struct {
	dars       map[DARRef]string
	vetted     map[string]map[string]bool
	uploads    []*adminproto.UploadDarRequest
	vets       []*adminproto.VetDarRequest
	unvets     []*adminproto.UnvetDarRequest
	validates  []*adminproto.ValidateDarRequest
	uploadErr  error
	vetErr     error
	dropVet    bool
	listCalls  int
	nameOfData func([]byte) DARRef
}

func newFakePackages() *fakePackages {
	return &fakePackages{
		dars:   map[DARRef]string{},
		vetted: map[string]map[string]bool{},
		nameOfData: func(b []byte) DARRef {
			name, version, _ := strings.Cut(string(b), "@")
			return DARRef{Name: name, Version: version}
		},
	}
}

func (f *fakePackages) markVetted(main, syncID string) {
	if f.dropVet {
		return
	}
	if f.vetted[main] == nil {
		f.vetted[main] = map[string]bool{}
	}
	f.vetted[main][syncID] = true
}

func (f *fakePackages) ListDars(context.Context, *adminproto.ListDarsRequest, ...grpc.CallOption) (*adminproto.ListDarsResponse, error) {
	f.listCalls++
	resp := &adminproto.ListDarsResponse{}
	for d, main := range f.dars {
		resp.Dars = append(resp.Dars, &adminproto.DarDescription{Main: main, Name: d.Name, Version: d.Version})
	}
	return resp, nil
}

func (f *fakePackages) UploadDar(_ context.Context, req *adminproto.UploadDarRequest, _ ...grpc.CallOption) (*adminproto.UploadDarResponse, error) {
	f.uploads = append(f.uploads, req)
	if f.uploadErr != nil {
		return nil, f.uploadErr
	}
	resp := &adminproto.UploadDarResponse{}
	for _, d := range req.GetDars() {
		ref := f.nameOfData(d.GetBytes())
		main := "main-" + ref.String()
		f.dars[ref] = main
		resp.DarIds = append(resp.DarIds, main)
		if req.GetVetAllPackages() && req.SynchronizerId != nil {
			f.markVetted(main, req.GetSynchronizerId())
		}
	}
	return resp, nil
}

func (f *fakePackages) VetDar(_ context.Context, req *adminproto.VetDarRequest, _ ...grpc.CallOption) (*adminproto.VetDarResponse, error) {
	f.vets = append(f.vets, req)
	if f.vetErr != nil {
		return nil, f.vetErr
	}
	f.markVetted(req.GetMainPackageId(), req.GetSynchronizerId())
	return &adminproto.VetDarResponse{}, nil
}

func (f *fakePackages) UnvetDar(_ context.Context, req *adminproto.UnvetDarRequest, _ ...grpc.CallOption) (*adminproto.UnvetDarResponse, error) {
	f.unvets = append(f.unvets, req)
	return &adminproto.UnvetDarResponse{}, nil
}

func (f *fakePackages) ValidateDar(_ context.Context, req *adminproto.ValidateDarRequest, _ ...grpc.CallOption) (*adminproto.ValidateDarResponse, error) {
	f.validates = append(f.validates, req)
	return &adminproto.ValidateDarResponse{MainPackageId: "main-" + f.nameOfData(req.GetData()).String()}, nil
}

type fakeLedger struct {
	pkgs       *fakePackages
	connected  []ledger.ConnectedSynchronizer
	connErr    error
	filters    []ledger.VettedPackagesFilter
	expiredFor map[string]bool
}

func (l *fakeLedger) GetParticipantId(context.Context) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: testParticipantID}, nil
}

func (l *fakeLedger) ConnectedSynchronizersAll(context.Context) ([]ledger.ConnectedSynchronizer, error) {
	return l.connected, l.connErr
}

func (l *fakeLedger) ListVettedPackages(_ context.Context, filter ledger.VettedPackagesFilter) ([]*lapiv2.VettedPackages, error) {
	l.filters = append(l.filters, filter)
	var out []*lapiv2.VettedPackages
	for _, syncID := range filter.SynchronizerIDs {
		row := &lapiv2.VettedPackages{ParticipantId: testParticipantID, SynchronizerId: syncID}
		for _, id := range filter.PackageIDs {
			if !l.pkgs.vetted[id][syncID] {
				continue
			}
			p := &lapiv2.VettedPackage{PackageId: id}
			if l.expiredFor[id] {
				p.ValidUntilExclusive = timestamppb.New(time.Now().Add(-time.Hour))
			}
			row.Packages = append(row.Packages, p)
		}
		out = append(out, row)
	}
	return out, nil
}

func (l *fakeLedger) dialer() LedgerDialer {
	return func(context.Context, *registry.State, string) (LedgerReader, func() error, error) {
		return l, noopClose, nil
	}
}

func failingLedger(context.Context, *registry.State, string) (LedgerReader, func() error, error) {
	return nil, nil, errors.New("ledger port not recorded")
}

func dar(ref string) DARFile { return DARFile{Bytes: []byte(ref)} }

func TestUploadVetsOnTheFirstSynchronizerThenVetsTheRest(t *testing.T) {
	pkgs := newFakePackages()
	res, err := Upload(context.Background(), pkgs, UploadRequest{
		DARs:          []DARFile{{Bytes: []byte("app@1.0.0"), Description: "app.dar"}},
		Vet:           true,
		Synchronize:   true,
		Synchronizers: []ledger.ConnectedSynchronizer{globalSync, appSync},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res, UploadResult{DarIDs: []string{"main-app-1.0.0"}, Synchronizers: []string{"global", "app-synchronizer"}}) {
		t.Errorf("result = %+v", res)
	}
	up := pkgs.uploads[0]
	if up.GetSynchronizerId() != globalSync.ID || !up.GetVetAllPackages() || !up.GetSynchronizeVetting() || up.GetDars()[0].GetDescription() != "app.dar" {
		t.Errorf("upload = %v", up)
	}
	if len(pkgs.vets) != 1 || pkgs.vets[0].GetSynchronizerId() != appSync.ID || pkgs.vets[0].GetMainPackageId() != "main-app-1.0.0" || !pkgs.vets[0].GetSynchronize() {
		t.Errorf("vets = %v", pkgs.vets)
	}
}

func TestUploadWithoutVettingOrTargetsSendsNoSynchronizer(t *testing.T) {
	for _, req := range []UploadRequest{
		{DARs: []DARFile{dar("app@1")}, Vet: false, Synchronizers: []ledger.ConnectedSynchronizer{globalSync, appSync}},
		{DARs: []DARFile{dar("app@1")}, Vet: true},
	} {
		pkgs := newFakePackages()
		res, err := Upload(context.Background(), pkgs, req)
		if err != nil {
			t.Fatal(err)
		}
		if pkgs.uploads[0].SynchronizerId != nil || len(pkgs.vets) != 0 || len(res.Synchronizers) != 0 {
			t.Errorf("vet=%v: upload %v vets %v result %+v", req.Vet, pkgs.uploads[0], pkgs.vets, res)
		}
	}
}

func TestUploadReportsAVetFailureWithWhatLanded(t *testing.T) {
	pkgs := newFakePackages()
	pkgs.vetErr = errors.New("topology rejected")
	res, err := Upload(context.Background(), pkgs, UploadRequest{
		DARs: []DARFile{dar("app@1")}, Vet: true,
		Synchronizers: []ledger.ConnectedSynchronizer{globalSync, appSync},
	})
	if err == nil || !strings.Contains(err.Error(), "on app-synchronizer") {
		t.Fatalf("err = %v", err)
	}
	if !reflect.DeepEqual(res.Synchronizers, []string{"global"}) || len(res.DarIDs) != 1 {
		t.Errorf("result = %+v", res)
	}
}

func TestValidateChecksEverySynchronizer(t *testing.T) {
	pkgs := newFakePackages()
	main, err := Validate(context.Background(), pkgs, []byte("app@1"), "app.dar", []ledger.ConnectedSynchronizer{globalSync, appSync})
	if err != nil || main != "main-app-1" {
		t.Fatalf("Validate = %q, %v", main, err)
	}
	if len(pkgs.validates) != 2 || pkgs.validates[0].GetSynchronizerId() != globalSync.ID || pkgs.validates[1].GetSynchronizerId() != appSync.ID {
		t.Errorf("validates = %v", pkgs.validates)
	}
	pkgs = newFakePackages()
	if _, err := Validate(context.Background(), pkgs, []byte("app@1"), "app.dar", nil); err != nil || pkgs.validates[0].SynchronizerId != nil {
		t.Errorf("no-target validate = %v, %v", pkgs.validates, err)
	}
}

func TestUnvet(t *testing.T) {
	pkgs := newFakePackages()
	done, err := Unvet(context.Background(), pkgs, "main-app", []ledger.ConnectedSynchronizer{appSync})
	if err != nil || !reflect.DeepEqual(done, []string{"app-synchronizer"}) {
		t.Fatalf("Unvet = %v, %v", done, err)
	}
	if pkgs.unvets[0].GetSynchronizerId() != appSync.ID || pkgs.unvets[0].GetMainPackageId() != "main-app" {
		t.Errorf("unvet = %v", pkgs.unvets[0])
	}
	pkgs = newFakePackages()
	if _, err := Unvet(context.Background(), pkgs, "main-app", nil); err != nil || pkgs.unvets[0].SynchronizerId != nil {
		t.Errorf("no-target unvet = %v, %v", pkgs.unvets, err)
	}
}

func TestSelectSynchronizers(t *testing.T) {
	connected := []ledger.ConnectedSynchronizer{appSync, globalSync}
	got, err := SelectSynchronizers(connected, nil)
	if err != nil || !reflect.DeepEqual(got, connected) {
		t.Errorf("default = %v, %v", got, err)
	}
	got, err = SelectSynchronizers(connected, []string{"global", appSync.ID, "app-synchronizer"})
	if err != nil || !reflect.DeepEqual(got, []ledger.ConnectedSynchronizer{globalSync, appSync}) {
		t.Errorf("refs = %v, %v", got, err)
	}
	if _, err := SelectSynchronizers(connected, []string{"other"}); !errors.Is(err, ledger.ErrUnknownSynchronizer) {
		t.Errorf("unknown = %v", err)
	}
}

func TestUploadTargets(t *testing.T) {
	ok := (&fakeLedger{connected: []ledger.ConnectedSynchronizer{appSync, globalSync}}).dialer()
	got, err := UploadTargets(context.Background(), ok, nil, "app-provider", []string{"app-synchronizer"})
	if err != nil || !reflect.DeepEqual(got, []ledger.ConnectedSynchronizer{appSync}) {
		t.Errorf("refs = %v, %v", got, err)
	}
	got, err = UploadTargets(context.Background(), failingLedger, nil, "app-provider", nil)
	if err != nil || got != nil {
		t.Errorf("a failed lookup without refs leaves the choice to the participant: %v, %v", got, err)
	}
	if _, err := UploadTargets(context.Background(), failingLedger, nil, "app-provider", []string{"global"}); err == nil || !strings.Contains(err.Error(), "synchronizers of app-provider") {
		t.Errorf("a failed lookup with refs = %v", err)
	}
}

func TestUnvetTargetsNeedsAChoiceWithSeveralSynchronizers(t *testing.T) {
	two := (&fakeLedger{connected: []ledger.ConnectedSynchronizer{appSync, globalSync}}).dialer()
	_, err := UnvetTargets(context.Background(), two, nil, "app-provider", nil)
	var required *SynchronizerRequiredError
	if !errors.As(err, &required) || err.Error() != "app-provider is connected to 2 synchronizers; pass `--synchronizer`" {
		t.Fatalf("err = %v", err)
	}
	got, err := UnvetTargets(context.Background(), two, nil, "app-provider", []string{"global"})
	if err != nil || !reflect.DeepEqual(got, []ledger.ConnectedSynchronizer{globalSync}) {
		t.Errorf("refs = %v, %v", got, err)
	}
	one := (&fakeLedger{connected: []ledger.ConnectedSynchronizer{globalSync}}).dialer()
	if got, err := UnvetTargets(context.Background(), one, nil, "sv", nil); err != nil || !reflect.DeepEqual(got, []ledger.ConnectedSynchronizer{globalSync}) {
		t.Errorf("single = %v, %v", got, err)
	}
	if got, err := UnvetTargets(context.Background(), failingLedger, nil, "sv", nil); err != nil || got != nil {
		t.Errorf("failed lookup = %v, %v", got, err)
	}
}

func TestWithSynchronizerHint(t *testing.T) {
	canton := errors.New("rpc error: code = FailedPrecondition desc = PACKAGE_SERVICE_CANNOT_AUTODETECT_SYNCHRONIZER(9,0): Cannot autodetect synchronizer")
	err := WithSynchronizerHint("localhost:3902", canton)
	if err.Error() != "localhost:3902 is connected to more than one synchronizer; pass `--synchronizer`" || !errors.Is(err, canton) {
		t.Errorf("hint = %v", err)
	}
	other := errors.New("permission denied")
	if WithSynchronizerHint("p", other) != other || WithSynchronizerHint("p", nil) != nil {
		t.Error("other errors must pass through")
	}
}

func vetTestState() *registry.State {
	return stateWith("app-provider")
}

func adminFor(pkgs *fakePackages) AdminDialer {
	return func(context.Context, admin.Config) (PackageAdmin, func() error, error) { return pkgs, noopClose, nil }
}

func TestEnsureVettedPerSynchronizer(t *testing.T) {
	appDAR := DARRef{Name: "app", Version: "1.0.0"}
	libDAR := DARRef{Name: "lib", Version: "2.0.0"}
	pkgs := newFakePackages()
	pkgs.dars[libDAR] = "main-lib-2.0.0"
	pkgs.vetted["main-lib-2.0.0"] = map[string]bool{globalSync.ID: true}
	lg := &fakeLedger{pkgs: pkgs, connected: []ledger.ConnectedSynchronizer{appSync, globalSync}}
	var events []VetEvent
	var loaded []DARRef

	roles, err := EnsureVetted(context.Background(), Dialers{Admin: adminFor(pkgs), Ledger: lg.dialer()}, VetRequest{
		State: vetTestState(),
		Roles: []string{"app-provider"},
		DARs:  []DARRef{appDAR, libDAR},
		Load: func(d DARRef) ([]byte, error) {
			loaded = append(loaded, d)
			return []byte(d.Name + "@" + d.Version), nil
		},
		Description: "bundle",
		OnEvent:     func(ev VetEvent) { events = append(events, ev) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(roles, []string{"app-provider"}) || !reflect.DeepEqual(loaded, []DARRef{appDAR}) {
		t.Errorf("roles %v loaded %v", roles, loaded)
	}
	if len(pkgs.uploads) != 1 || pkgs.uploads[0].GetSynchronizerId() != appSync.ID {
		t.Errorf("uploads = %v", pkgs.uploads)
	}
	var vetted []string
	for _, v := range pkgs.vets {
		vetted = append(vetted, v.GetMainPackageId()+"@"+v.GetSynchronizerId())
	}
	if !reflect.DeepEqual(vetted, []string{"main-app-1.0.0@" + globalSync.ID, "main-lib-2.0.0@" + appSync.ID}) {
		t.Errorf("vets = %v", vetted)
	}
	if lg.filters[0].ParticipantIDs[0] != testParticipantID || !reflect.DeepEqual(lg.filters[0].SynchronizerIDs, []string{appSync.ID, globalSync.ID}) {
		t.Errorf("filter = %+v", lg.filters[0])
	}
	last := events[len(events)-1]
	if last.Stage != StageVetted || last.DAR != libDAR || !reflect.DeepEqual(last.Synchronizers, []string{"app-synchronizer"}) {
		t.Errorf("events = %+v", events)
	}

	pkgs.uploads, pkgs.vets = nil, nil
	if _, err := EnsureVetted(context.Background(), Dialers{Admin: adminFor(pkgs), Ledger: lg.dialer()}, VetRequest{
		State: vetTestState(), Roles: []string{"app-provider"}, DARs: []DARRef{appDAR, libDAR},
		Load: func(DARRef) ([]byte, error) { t.Fatal("nothing to load"); return nil, nil },
	}); err != nil || len(pkgs.uploads)+len(pkgs.vets) != 0 {
		t.Errorf("second run: err %v uploads %v vets %v", err, pkgs.uploads, pkgs.vets)
	}
}

func TestEnsureVettedOnTheChosenSynchronizerOnly(t *testing.T) {
	appDAR := DARRef{Name: "app", Version: "1.0.0"}
	pkgs := newFakePackages()
	lg := &fakeLedger{pkgs: pkgs, connected: []ledger.ConnectedSynchronizer{appSync, globalSync}}
	_, err := EnsureVetted(context.Background(), Dialers{Admin: adminFor(pkgs), Ledger: lg.dialer()}, VetRequest{
		State: vetTestState(), Roles: []string{"app-provider"}, DARs: []DARRef{appDAR},
		Synchronizers: []string{"global"},
		Load:          func(d DARRef) ([]byte, error) { return []byte("app@1.0.0"), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if pkgs.uploads[0].GetSynchronizerId() != globalSync.ID || len(pkgs.vets) != 0 {
		t.Errorf("uploads %v vets %v", pkgs.uploads, pkgs.vets)
	}
}

func TestEnsureVettedFailsWhenVettingDoesNotLand(t *testing.T) {
	for name, setup := range map[string]func(*fakePackages, *fakeLedger){
		"dropped":   func(p *fakePackages, _ *fakeLedger) { p.dropVet = true },
		"expired":   func(_ *fakePackages, l *fakeLedger) { l.expiredFor = map[string]bool{"main-app-1.0.0": true} },
		"vet error": func(p *fakePackages, _ *fakeLedger) { p.vetErr = errors.New("rejected") },
	} {
		t.Run(name, func(t *testing.T) {
			pkgs := newFakePackages()
			lg := &fakeLedger{pkgs: pkgs, connected: []ledger.ConnectedSynchronizer{appSync, globalSync}}
			setup(pkgs, lg)
			_, err := EnsureVetted(context.Background(), Dialers{Admin: adminFor(pkgs), Ledger: lg.dialer()}, VetRequest{
				State: vetTestState(), Roles: []string{"app-provider"}, DARs: []DARRef{{Name: "app", Version: "1.0.0"}},
				Load: func(DARRef) ([]byte, error) { return []byte("app@1.0.0"), nil },
			})
			if err == nil || !strings.Contains(err.Error(), "app-1.0.0") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestEnsureVettedKeepsTheListDarsPathWithOneSynchronizer(t *testing.T) {
	for name, dial := range map[string]LedgerDialer{
		"one connection": (&fakeLedger{connected: []ledger.ConnectedSynchronizer{globalSync}}).dialer(),
		"no ledger":      failingLedger,
		"lookup error":   (&fakeLedger{connErr: errors.New("unimplemented")}).dialer(),
	} {
		t.Run(name, func(t *testing.T) {
			pkgs := newFakePackages()
			_, err := EnsureVetted(context.Background(), Dialers{Admin: adminFor(pkgs), Ledger: dial}, VetRequest{
				State: vetTestState(), Roles: []string{"app-provider"}, DARs: []DARRef{{Name: "app", Version: "1.0.0"}},
				Synchronizers: []string{"global"},
				Load:          func(DARRef) ([]byte, error) { return []byte("app@1.0.0"), nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(pkgs.uploads) != 1 || pkgs.uploads[0].SynchronizerId != nil || pkgs.listCalls != 2 {
				t.Errorf("uploads %v lists %d", pkgs.uploads, pkgs.listCalls)
			}
		})
	}
}

func TestEnsureVettedNamesTheFlagWhenCantonCannotPick(t *testing.T) {
	pkgs := newFakePackages()
	pkgs.uploadErr = errors.New("PACKAGE_SERVICE_CANNOT_AUTODETECT_SYNCHRONIZER(9,0): Cannot autodetect synchronizer")
	_, err := EnsureVetted(context.Background(), Dialers{Admin: adminFor(pkgs), Ledger: failingLedger}, VetRequest{
		State: vetTestState(), Roles: []string{"app-provider"}, DARs: []DARRef{{Name: "app", Version: "1.0.0"}},
		Load: func(DARRef) ([]byte, error) { return []byte("app@1.0.0"), nil },
	})
	var required *SynchronizerRequiredError
	if !errors.As(err, &required) {
		t.Fatalf("err = %v", err)
	}
}

func TestEnsureVettedRejectsAnUnknownSynchronizer(t *testing.T) {
	pkgs := newFakePackages()
	lg := &fakeLedger{pkgs: pkgs, connected: []ledger.ConnectedSynchronizer{appSync, globalSync}}
	_, err := EnsureVetted(context.Background(), Dialers{Admin: adminFor(pkgs), Ledger: lg.dialer()}, VetRequest{
		State: vetTestState(), Roles: []string{"app-provider"}, DARs: []DARRef{{Name: "app", Version: "1.0.0"}},
		Synchronizers: []string{"other"},
		Load:          func(DARRef) ([]byte, error) { return []byte("app@1.0.0"), nil },
	})
	if !errors.Is(err, ledger.ErrUnknownSynchronizer) || len(pkgs.uploads) != 0 {
		t.Errorf("err %v uploads %v", err, pkgs.uploads)
	}
}
