package dar

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
	"google.golang.org/grpc"
)

func darMux(t *testing.T) (*httptest.Server, *stream.Hub) {
	t.Helper()
	mux := http.NewServeMux()
	hub := stream.New()
	Mount(mux, hub)
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		srv.Close()
		hub.Close()
	})
	return srv, hub
}

func TestDARInspect_RejectsInvalidPackageID(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv, _ := darMux(t)

	resp, err := http.Get(srv.URL + "/api/instances/demo/dar/notahex/inspect")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}

func TestDARDiff_RejectsSameID(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv, _ := darMux(t)
	id := strings.Repeat("a", 64)
	resp, err := http.Get(srv.URL + "/api/instances/demo/dar/diff?a=" + id + "&b=" + id)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}

func TestDARDiff_RejectsInvalidIDs(t *testing.T) {
	srv, _ := darMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/demo/dar/diff?a=foo&b=bar")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}

func TestDARVettingToggle_RejectsInvalidRole(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	seedDARInstance(t, "demo", map[string]int{"app-user": 2902})
	srv, _ := darMux(t)
	id := strings.Repeat("a", 64)
	body := bytes.NewReader([]byte(`{"vetted":true}`))
	req, err := http.NewRequest("POST",
		srv.URL+"/api/instances/demo/dar/"+id+"/vetting/admin", body)
	if err != nil {
		t.Fatalf("new req: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}

func TestDARVettingToggle_RejectsUnknownBodyField(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv, _ := darMux(t)
	id := strings.Repeat("a", 64)
	body := bytes.NewReader([]byte(`{"Vet": true}`))
	req, _ := http.NewRequest("POST",
		srv.URL+"/api/instances/demo/dar/"+id+"/vetting/app-user", body)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}

func TestDARWatchPublish_RejectsUnknownEvent(t *testing.T) {
	srv, _ := darMux(t)
	body := bytes.NewReader([]byte(`{"instance":"demo","event":"made_up","at":1}`))
	resp, err := http.Post(srv.URL+"/api/dar/watch/publish", "application/json", body)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}

func TestDARWatchPublish_AcceptsValidEvent(t *testing.T) {
	srv, hub := darMux(t)

	topic := WatchTopic("demo", "*")
	ch, cancel := hub.Subscribe(topic)
	defer cancel()

	body := bytes.NewReader([]byte(
		`{"instance":"demo","event":"rebuild_finished","at":1700000000,"detail":"foo.dar"}`))
	resp, err := http.Post(srv.URL+"/api/dar/watch/publish", "application/json", body)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("want 202, got %d", resp.StatusCode)
	}

	var received []byte
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ev := <-ch
		received = ev.Data
	}()
	wg.Wait()

	var got map[string]any
	if err := json.Unmarshal(received, &got); err != nil {
		t.Fatalf("decode event: %v\nraw: %s", err, received)
	}
	if got["instance"] != "demo" {
		t.Errorf("instance: want demo, got %v", got["instance"])
	}
	if got["event"] != "rebuild_finished" {
		t.Errorf("event: want rebuild_finished, got %v", got["event"])
	}
}

func TestDARWatchEvents_RejectsBadInstanceName(t *testing.T) {
	srv, _ := darMux(t)
	resp, err := http.Get(srv.URL + "/api/dar/watch/events?instance=..%2Fetc")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}

func TestStructuralDiff_DetectsAddedTemplate(t *testing.T) {

}

func TestDARList_RejectsInvalidName(t *testing.T) {
	srv, _ := darMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/..%2Fetc/dar")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}

type darPackageStub struct {
	adminproto.UnimplementedPackageServiceServer

	mu         sync.Mutex
	uploadReqs []*adminproto.UploadDarRequest

	listResp *adminproto.ListDarsResponse
	darIDs   []string
}

func (s *darPackageStub) ListDars(_ context.Context, _ *adminproto.ListDarsRequest) (*adminproto.ListDarsResponse, error) {
	return s.listResp, nil
}

func (s *darPackageStub) UploadDar(_ context.Context, req *adminproto.UploadDarRequest) (*adminproto.UploadDarResponse, error) {
	s.mu.Lock()
	s.uploadReqs = append(s.uploadReqs, req)
	s.mu.Unlock()
	return &adminproto.UploadDarResponse{DarIds: s.darIDs}, nil
}

func (s *darPackageStub) uploadCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.uploadReqs)
}

func startDARStub(t *testing.T, stub *darPackageStub) int {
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

func seedDARInstance(t *testing.T, name string, ports map[string]int) {
	t.Helper()
	s := registry.NewState(name, "0.6.4")
	s.ComposeProject = "canton-" + name
	s.DockerNetwork = name
	s.ContainerPrefix = name + "-"
	s.ProjectDir = t.TempDir()
	s.DataDir = t.TempDir()
	s.Status = registry.StatusRunning
	for role, port := range ports {
		s.Ports["participant_admin_"+role] = port
		s.Credentials[role] = registry.Credential{Role: role, User: role, JWT: "dev-jwt-" + role}
	}
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed %q: %v", name, err)
	}
}

func darUploadBody(t *testing.T, roles []string, filename string, fileBytes []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, r := range roles {
		if err := mw.WriteField("roles", r); err != nil {
			t.Fatalf("write roles field: %v", err)
		}
	}
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := fw.Write(fileBytes); err != nil {
		t.Fatalf("write file part: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return &buf, mw.FormDataContentType()
}

func TestDARList_HappyPath(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	stub := &darPackageStub{
		listResp: &adminproto.ListDarsResponse{
			Dars: []*adminproto.DarDescription{
				{Main: "id1", Name: "splice-wallet", Version: "0.1.5", Description: "wallet"},
				{Main: "id2", Name: "daml-prim", Version: "0.0.0"},
			},
		},
	}
	port := startDARStub(t, stub)
	seedDARInstance(t, "demo", map[string]int{"app-provider": port})

	srv, _ := darMux(t)
	resp, err := http.Get(srv.URL + "/api/instances/demo/dar")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var got struct {
		Instance string `json:"instance"`
		Role     string `json:"role"`
		Dars     []struct {
			Main, Name, Version, Description string
		} `json:"dars"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Instance != "demo" || got.Role != "app-provider" {
		t.Errorf("instance/role = %q/%q, want demo/app-provider", got.Instance, got.Role)
	}
	if len(got.Dars) != 2 {
		t.Fatalf("dars count = %d, want 2", len(got.Dars))
	}
	if got.Dars[0].Name != "splice-wallet" || got.Dars[0].Version != "0.1.5" || got.Dars[0].Description != "wallet" {
		t.Errorf("first dar row not projected faithfully: %+v", got.Dars[0])
	}
}

func TestDARUpload_HappyPath(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	stub := &darPackageStub{darIDs: []string{"uploaded-id-1"}}
	port := startDARStub(t, stub)
	seedDARInstance(t, "demo", map[string]int{"app-user": port})

	srv, _ := darMux(t)
	body, ct := darUploadBody(t, []string{"app-user"}, "app.dar", []byte("dar-bytes"))
	resp, err := http.Post(srv.URL+"/api/instances/demo/dar", ct, body)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, raw)
	}
	var got struct {
		Instance      string `json:"instance"`
		TotalUploaded int    `json:"total_uploaded"`
		Results       []struct {
			Role   string   `json:"role"`
			OK     bool     `json:"ok"`
			DarIDs []string `json:"dar_ids"`
			Count  int      `json:"count"`
			Error  string   `json:"error"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.TotalUploaded != 1 {
		t.Errorf("total_uploaded = %d, want 1", got.TotalUploaded)
	}
	if len(got.Results) != 1 || !got.Results[0].OK || got.Results[0].Count != 1 {
		t.Fatalf("results not as expected: %+v", got.Results)
	}
	if stub.uploadCount() != 1 {
		t.Errorf("server saw %d uploads, want 1", stub.uploadCount())
	}
	req := stub.uploadReqs[0]
	if !req.GetVetAllPackages() || !req.GetSynchronizeVetting() {
		t.Errorf("vetting flags not forced on: vet=%v sync=%v",
			req.GetVetAllPackages(), req.GetSynchronizeVetting())
	}
	if string(req.GetDars()[0].GetBytes()) != "dar-bytes" {
		t.Errorf("dar bytes not forwarded to participant")
	}
}

func TestDARUpload_PartialFailure(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	stub := &darPackageStub{darIDs: []string{"id-x"}}
	port := startDARStub(t, stub)
	seedDARInstance(t, "demo", map[string]int{"app-user": port})

	srv, _ := darMux(t)
	body, ct := darUploadBody(t, []string{"app-user", "sv"}, "app.dar", []byte("payload"))
	resp, err := http.Post(srv.URL+"/api/instances/demo/dar", ct, body)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 200 (partial failure is a 200 envelope); body=%s", resp.StatusCode, raw)
	}
	var got struct {
		TotalUploaded int `json:"total_uploaded"`
		Results       []struct {
			Role  string `json:"role"`
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.TotalUploaded != 1 {
		t.Errorf("total_uploaded = %d, want 1 (only app-user succeeded)", got.TotalUploaded)
	}
	byRole := map[string]bool{}
	errByRole := map[string]string{}
	for _, r := range got.Results {
		byRole[r.Role] = r.OK
		errByRole[r.Role] = r.Error
	}
	if !byRole["app-user"] {
		t.Errorf("app-user should have succeeded: %+v", got.Results)
	}
	if byRole["sv"] {
		t.Errorf("sv should have failed (no recorded port): %+v", got.Results)
	}
	if !strings.Contains(errByRole["sv"], "port not recorded") {
		t.Errorf("sv error should explain the missing port, got %q", errByRole["sv"])
	}
}

func TestDARUpload_TooLargeMapsTo413(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv, _ := darMux(t)

	big := make([]byte, darUploadMax+1024)
	body, ct := darUploadBody(t, []string{"app-user"}, "huge.dar", big)
	resp, err := http.Post(srv.URL+"/api/instances/demo/dar", ct, body)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 413; body=%s", resp.StatusCode, raw)
	}
}

func darUploadFields(t *testing.T, fields map[string][]string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for key, values := range fields {
		for _, v := range values {
			if err := mw.WriteField(key, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	fw, err := mw.CreateFormFile("file", "app.dar")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("dar-bytes"))
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, mw.FormDataContentType()
}

func TestDARUpload_ParticipantFields(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	stub := &darPackageStub{darIDs: []string{"uploaded-id-1"}}
	port := startDARStub(t, stub)
	seedDARInstance(t, "demo", map[string]int{"app-user": port})
	srv, _ := darMux(t)

	cases := []struct {
		name   string
		fields map[string][]string
		code   int
		body   string
	}{
		{"participants", map[string][]string{"participants": {"app-user"}}, http.StatusOK, `"participant": "app-user"`},
		{"participant", map[string][]string{"participant": {"app-user"}}, http.StatusOK, `"participant": "app-user"`},
		{"agreeing lists", map[string][]string{"participants": {"app-user"}, "roles": {"app-user"}}, http.StatusOK, `"role": "app-user"`},
		{"disagreeing lists", map[string][]string{"participants": {"app-user"}, "roles": {"sv"}}, http.StatusBadRequest, "participants and roles disagree"},
		{"disagreeing single", map[string][]string{"participant": {"app-user"}, "role": {"sv"}}, http.StatusBadRequest, "participant and role disagree"},
		{"unknown participant", map[string][]string{"participant": {"bank"}}, http.StatusBadRequest, `unknown participant \"bank\" on instance \"demo\" (participants: app-provider, app-user, sv)`},
		{"unknown participant in a list", map[string][]string{"participants": {"app-user", "bank"}}, http.StatusBadRequest, "invalid role: bank"},
		{"empty participants", map[string][]string{"participants": {""}}, http.StatusBadRequest, "no target participants selected"},
		{"empty roles", map[string][]string{"roles": {""}}, http.StatusBadRequest, "no target participants selected"},
		{"roles without a name", map[string][]string{"roles": {" , "}}, http.StatusBadRequest, "no target participants selected"},
		{"empty role", map[string][]string{"role": {""}}, http.StatusOK, `"participant": "app-provider"`},
		{"no field", nil, http.StatusOK, `"participant": "app-provider"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body, ct := darUploadFields(t, c.fields)
			resp, err := http.Post(srv.URL+"/api/instances/demo/dar", ct, body)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != c.code || !strings.Contains(string(raw), c.body) {
				t.Errorf("status = %d body = %s; want %d containing %q", resp.StatusCode, raw, c.code, c.body)
			}
		})
	}
}
