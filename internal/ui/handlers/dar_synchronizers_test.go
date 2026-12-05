package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"mime/multipart"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc"
)

type vettingDARStub struct {
	darPackageStub
	vetMu   sync.Mutex
	vetReqs []*adminproto.VetDarRequest
}

func (s *vettingDARStub) VetDar(_ context.Context, req *adminproto.VetDarRequest) (*adminproto.VetDarResponse, error) {
	s.vetMu.Lock()
	defer s.vetMu.Unlock()
	s.vetReqs = append(s.vetReqs, req)
	return &adminproto.VetDarResponse{}, nil
}

type connectedOnly []ledger.ConnectedSynchronizer

func (c connectedOnly) GetParticipantId(context.Context) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: "participant::1220"}, nil
}

func (c connectedOnly) ConnectedSynchronizersAll(context.Context) ([]ledger.ConnectedSynchronizer, error) {
	return c, nil
}

func (c connectedOnly) ListVettedPackages(context.Context, ledger.VettedPackagesFilter) ([]*lapiv2.VettedPackages, error) {
	return nil, nil
}

func withUploadLedger(t *testing.T, connected ...ledger.ConnectedSynchronizer) {
	t.Helper()
	prev := darLedger
	darLedger = func(context.Context, *registry.State, string) (darops.LedgerReader, func() error, error) {
		return connectedOnly(connected), func() error { return nil }, nil
	}
	t.Cleanup(func() { darLedger = prev })
}

func startVettingDARStub(t *testing.T, stub *vettingDARStub) int {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	adminproto.RegisterPackageServiceServer(srv, stub)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().(*net.TCPAddr).Port
}

func postDARWithSynchronizers(t *testing.T, url string, synchronizers []string) []struct {
	OK            bool     `json:"ok"`
	Synchronizers []string `json:"synchronizers"`
	Error         string   `json:"error"`
} {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("roles", "app-provider")
	for _, s := range synchronizers {
		_ = mw.WriteField("synchronizers", s)
	}
	fw, _ := mw.CreateFormFile("file", "app.dar")
	_, _ = fw.Write([]byte("dar-bytes"))
	_ = mw.Close()
	resp, err := http.Post(url, mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got struct {
		Results []struct {
			OK            bool     `json:"ok"`
			Synchronizers []string `json:"synchronizers"`
			Error         string   `json:"error"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d decode %v", resp.StatusCode, err)
	}
	return got.Results
}

func TestDARUpload_SynchronizerTargets(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	global := ledger.ConnectedSynchronizer{Alias: "global", ID: "global-domain::1220a"}
	app := ledger.ConnectedSynchronizer{Alias: "app-synchronizer", ID: "app-synchronizer::1220b"}
	withUploadLedger(t, app, global)

	cases := []struct {
		name       string
		refs       []string
		uploadSync string
		vetSyncs   []string
		want       []string
		wantErr    string
	}{
		{name: "default", uploadSync: app.ID, vetSyncs: []string{global.ID}, want: []string{"app-synchronizer", "global"}},
		{name: "chosen", refs: []string{"global"}, uploadSync: global.ID, want: []string{"global"}},
		{name: "unknown", refs: []string{"other"}, wantErr: "unknown synchronizer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := &vettingDARStub{darPackageStub: darPackageStub{darIDs: []string{"main-app"}}}
			seedDARInstance(t, "demo", map[string]int{"app-provider": startVettingDARStub(t, stub)})
			srv, _ := darMux(t)
			results := postDARWithSynchronizers(t, srv.URL+"/api/instances/demo/dar", tc.refs)
			if len(results) != 1 {
				t.Fatalf("results = %+v", results)
			}
			if tc.wantErr != "" {
				if results[0].OK || !strings.Contains(results[0].Error, tc.wantErr) || stub.uploadCount() != 0 {
					t.Errorf("result %+v uploads %d", results[0], stub.uploadCount())
				}
				return
			}
			if !results[0].OK || !reflect.DeepEqual(results[0].Synchronizers, tc.want) {
				t.Errorf("result = %+v", results[0])
			}
			if got := stub.uploadReqs[0].GetSynchronizerId(); got != tc.uploadSync {
				t.Errorf("upload synchronizer = %q", got)
			}
			var vetted []string
			for _, v := range stub.vetReqs {
				vetted = append(vetted, v.GetSynchronizerId())
			}
			if !reflect.DeepEqual(vetted, tc.vetSyncs) {
				t.Errorf("vetted on %v", vetted)
			}
		})
	}
}

type vettedLedger struct {
	connectedOnly
	vetted map[string]bool
}

func (l *vettedLedger) ListVettedPackages(_ context.Context, f ledger.VettedPackagesFilter) ([]*lapiv2.VettedPackages, error) {
	var out []*lapiv2.VettedPackages
	for _, id := range f.SynchronizerIDs {
		row := &lapiv2.VettedPackages{ParticipantId: "participant::1220", SynchronizerId: id}
		if l.vetted[id] {
			row.Packages = []*lapiv2.VettedPackage{{PackageId: f.PackageIDs[0]}}
		}
		out = append(out, row)
	}
	return out, nil
}

func withLedgerReader(t *testing.T, reader darops.LedgerReader) {
	t.Helper()
	prev := darLedger
	darLedger = func(context.Context, *registry.State, string) (darops.LedgerReader, func() error, error) {
		return reader, func() error { return nil }, nil
	}
	t.Cleanup(func() { darLedger = prev })
}

func TestDARVettingList_PerSynchronizer(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	global := ledger.ConnectedSynchronizer{Alias: "global", ID: "global-domain::1220a"}
	app := ledger.ConnectedSynchronizer{Alias: "app-synchronizer", ID: "app-synchronizer::1220b"}
	withLedgerReader(t, &vettedLedger{connectedOnly: connectedOnly{app, global}, vetted: map[string]bool{app.ID: true}})
	seedDARInstance(t, "demo", map[string]int{"app-provider": 1})
	srv, _ := darMux(t)
	id := strings.Repeat("a", 64)
	resp, err := http.Get(srv.URL + "/api/instances/demo/dar/" + id + "/vetting")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got struct {
		Participants []struct {
			Participant  string `json:"participant"`
			Synchronizer string `json:"synchronizer"`
			Vetted       bool   `json:"vetted"`
		} `json:"participants"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d decode %v", resp.StatusCode, err)
	}
	if len(got.Participants) == 0 {
		t.Fatal("no rows")
	}
	for _, r := range got.Participants {
		if r.Vetted != (r.Synchronizer == "app-synchronizer") || r.Synchronizer == "" {
			t.Errorf("row %+v", r)
		}
	}

	resp, err = http.Get(srv.URL + "/api/instances/demo/dar/" + id + "/vetting?synchronizer=app-synchronizer")
	if err != nil {
		t.Fatalf("GET filtered: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	got.Participants = nil
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("filtered: status %d decode %v", resp.StatusCode, err)
	}
	for _, r := range got.Participants {
		if r.Synchronizer != "app-synchronizer" || !r.Vetted {
			t.Errorf("filtered row %+v", r)
		}
	}

	resp, err = http.Get(srv.URL + "/api/instances/demo/dar/" + id + "/vetting?synchronizer=other")
	if err != nil {
		t.Fatalf("GET unknown: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(buf.String(), "unknown synchronizer") {
		t.Errorf("unknown synchronizer: %d %s", resp.StatusCode, buf.String())
	}
}

func postVetting(t *testing.T, url, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.String()
}

func (s *vettingDARStub) GetDarContents(_ context.Context, req *adminproto.GetDarContentsRequest) (*adminproto.GetDarContentsResponse, error) {
	return &adminproto.GetDarContentsResponse{Packages: []*adminproto.PackageDescription{
		{PackageId: req.GetMainPackageId()},
		{PackageId: "dep"},
	}}, nil
}

type ledgerVetter struct {
	connectedOnly
	vetted  map[string]map[string]bool
	updates []ledger.VettingUpdate
	err     error
}

func (v *ledgerVetter) UpdateVettedPackages(_ context.Context, u ledger.VettingUpdate) (*adminv2.UpdateVettedPackagesResponse, error) {
	v.updates = append(v.updates, u)
	if v.err != nil {
		return nil, v.err
	}
	past := v.vetted[u.SynchronizerID]
	next := maps.Clone(past)
	for _, id := range u.Vet {
		next[id] = true
	}
	for _, id := range u.Unvet {
		delete(next, id)
	}
	if !u.DryRun {
		v.vetted[u.SynchronizerID] = next
	}
	return &adminv2.UpdateVettedPackagesResponse{PastVettedPackages: packageSet(past), NewVettedPackages: packageSet(next)}, nil
}

func packageSet(ids map[string]bool) *lapiv2.VettedPackages {
	out := &lapiv2.VettedPackages{}
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		out.Packages = append(out.Packages, &lapiv2.VettedPackage{PackageId: id, PackageName: "app", PackageVersion: "1.0.0"})
	}
	return out
}

func withLedgerVetter(t *testing.T, v *ledgerVetter) {
	t.Helper()
	prev := darLedgerVetter
	darLedgerVetter = func(context.Context, *registry.State, string) (darops.LedgerVetter, func() error, error) {
		return v, func() error { return nil }, nil
	}
	t.Cleanup(func() { darLedgerVetter = prev })
}

func TestDARVettingToggle_PreviewAndApplyPerSynchronizer(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	global := ledger.ConnectedSynchronizer{Alias: "global", ID: "global-domain::1220a"}
	app := ledger.ConnectedSynchronizer{Alias: "app-synchronizer", ID: "app-synchronizer::1220b"}
	main := strings.Repeat("a", 64)
	v := &ledgerVetter{
		connectedOnly: connectedOnly{global, app},
		vetted:        map[string]map[string]bool{global.ID: {"dep": true}, app.ID: {"dep": true}},
	}
	withLedgerVetter(t, v)
	stub := &vettingDARStub{}
	seedDARInstance(t, "demo", map[string]int{"app-provider": startVettingDARStub(t, stub)})
	srv, _ := darMux(t)
	url := srv.URL + "/api/instances/demo/dar/" + main + "/vetting/app-provider"
	type response struct {
		Vetted  bool                     `json:"vetted"`
		DryRun  bool                     `json:"dry_run"`
		Changes []types.DARVettingChange `json:"changes"`
	}
	post := func(body string) (int, response, string) {
		status, raw := postVetting(t, url, body)
		var got response
		_ = json.Unmarshal([]byte(raw), &got)
		return status, got, raw
	}
	added := []types.DARVettingChange{{Synchronizer: "app-synchronizer", Added: []types.DARPackageRef{{PackageID: main, Name: "app", Version: "1.0.0"}}}}

	status, got, raw := post(`{"vetted":true,"synchronizer":"app-synchronizer","dry_run":true}`)
	if status != http.StatusOK || !got.DryRun || !reflect.DeepEqual(got.Changes, added) {
		t.Fatalf("preview: %d %s", status, raw)
	}
	if v.vetted[app.ID][main] || len(v.updates) != 1 || !v.updates[0].DryRun || !reflect.DeepEqual(v.updates[0].Vet, []string{main, "dep"}) {
		t.Errorf("preview changed state: %v %+v", v.vetted, v.updates)
	}

	status, got, raw = post(`{"vetted":true,"synchronizer":"app-synchronizer"}`)
	if status != http.StatusOK || got.DryRun || !got.Vetted || !reflect.DeepEqual(got.Changes, added) {
		t.Fatalf("apply: %d %s", status, raw)
	}
	if !v.vetted[app.ID][main] || v.vetted[global.ID][main] || len(stub.vetReqs) != 0 {
		t.Errorf("vetted %v admin vets %+v", v.vetted, stub.vetReqs)
	}

	v.updates = nil
	for body, want := range map[string]string{
		`{"vetted":false}`:                        "connected to 2 synchronizers",
		`{"vetted":false,"synchronizer":"other"}`: "unknown synchronizer",
	} {
		if status, raw := postVetting(t, url, body); status != http.StatusBadRequest || !strings.Contains(raw, want) {
			t.Errorf("%s: %d %s", body, status, raw)
		}
	}
	if len(v.updates) != 0 {
		t.Errorf("rejected requests reached the ledger: %+v", v.updates)
	}

	status, got, raw = post(`{"vetted":false,"synchronizer":"app-synchronizer"}`)
	removed := []types.DARVettingChange{{Synchronizer: "app-synchronizer", Removed: []types.DARPackageRef{{PackageID: main, Name: "app", Version: "1.0.0"}}}}
	if status != http.StatusOK || !reflect.DeepEqual(got.Changes, removed) || !reflect.DeepEqual(v.updates[1].Unvet, []string{main}) {
		t.Fatalf("unvet: %d %s %+v", status, raw, v.updates)
	}
	if !v.vetted[app.ID]["dep"] {
		t.Errorf("unvet removed the dependency: %v", v.vetted)
	}

	v.err = errors.New("rpc error: code = Unimplemented desc = unknown service")
	if status, raw := postVetting(t, url, `{"vetted":true}`); status != http.StatusPreconditionFailed || !strings.Contains(raw, "VETTING_UNSUPPORTED") {
		t.Errorf("unsupported: %d %s", status, raw)
	}
}
