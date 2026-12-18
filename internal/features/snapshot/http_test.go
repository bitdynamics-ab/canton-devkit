package snapshot

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func snapshotMux(t *testing.T) *httptest.Server {
	t.Helper()
	srv, _ := snapshotMuxWithHub(t, registryDeps())
	return srv
}

func snapshotMuxWithHub(t *testing.T, deps Deps) (*httptest.Server, *stream.Hub) {
	t.Helper()
	hub := stream.New()
	t.Cleanup(hub.Close)
	mux := http.NewServeMux()
	Mount(mux, hub, deps)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, hub
}

func TestMountSnapshot_RejectsInvalidName(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := snapshotMux(t)
	resp, err := http.Post(srv.URL+"/api/instances/..%2Fetc%2Fpasswd/snapshot",
		"application/octet-stream", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}

func TestMountSnapshot_NotFoundForUnknownInstance(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := snapshotMux(t)
	resp, err := http.Post(srv.URL+"/api/instances/ghost/snapshot",
		"application/octet-stream", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("want 404, got %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "INSTANCE_NOT_FOUND") {
		t.Fatalf("want body to contain INSTANCE_NOT_FOUND, got %s", body)
	}
}

func TestMountRestore_RejectsEmptyMultipart(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := snapshotMux(t)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("name", "pebble")
	_ = mw.Close()
	resp, err := http.Post(srv.URL+"/api/instances/restore",
		mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}

func TestMountRestore_RejectsInvalidName(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := snapshotMux(t)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("name", "../etc/passwd")
	fw, _ := mw.CreateFormFile("file", "x.tgz")
	_, _ = fw.Write([]byte("not really a tar"))
	_ = mw.Close()
	resp, err := http.Post(srv.URL+"/api/instances/restore",
		mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
}

func TestMountRestore_RejectsCorruptArchive(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := snapshotMux(t)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("name", "pebble")
	fw, _ := mw.CreateFormFile("file", "bogus.tgz")
	_, _ = fw.Write(bytes.Repeat([]byte{0x41}, 64))
	_ = mw.Close()
	resp, err := http.Post(srv.URL+"/api/instances/restore",
		mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400 (corrupt archive maps to user error), got %d",
			resp.StatusCode)
	}
}

func TestMountSnapshot_PathValueWiring(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	srv := snapshotMux(t)
	resp, err := http.Post(srv.URL+"/api/instances/well-formed/snapshot",
		"application/octet-stream", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("want 404 (name parsed, instance not found), got %d",
			resp.StatusCode)
	}
	_, err = registry.Read("well-formed")
	if err == nil {
		t.Fatalf("registry unexpectedly contains 'well-formed'")
	}
}

func seedSnapshotState(t *testing.T, name string, status registry.Status) {
	t.Helper()
	s := registry.NewState(name, "0.6.4")
	s.ComposeProject = "canton-" + name
	s.DockerNetwork = name
	s.ContainerPrefix = name + "-"
	s.ProjectDir = t.TempDir()
	s.DataDir = t.TempDir()
	s.Status = status
	if err := registry.Write(s); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

func TestMountSnapshot_RunningInstanceIsConsistentNoWarning(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	fa := &fakeArchiver{Dump: []byte("-- pg_dumpall\n"), DBCount: 3}
	restore := setArchiverForTest(fa)
	defer restore()
	seedSnapshotState(t, "run", registry.StatusRunning)

	srv := snapshotMux(t)
	resp, err := http.Post(srv.URL+"/api/instances/run/snapshot",
		"application/octet-stream", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("want 200, got %d; body=%s", resp.StatusCode, body)
	}
	if warn := resp.Header.Get("X-Snapshot-Warning"); warn != "" {
		t.Errorf("a quiesced snapshot must NOT set X-Snapshot-Warning, got %q", warn)
	}
	if !fa.Quiesced || !fa.Resumed {
		t.Errorf("UI snapshot must quiesce+resume writers: quiesced=%v resumed=%v", fa.Quiesced, fa.Resumed)
	}
}

func TestMountSnapshot_StoppedInstanceRefused(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	restore := setArchiverForTest(&fakeArchiver{Dump: []byte("x")})
	defer restore()
	seedSnapshotState(t, "stp", registry.StatusStopped)

	srv := snapshotMux(t)
	resp, err := http.Post(srv.URL+"/api/instances/stp/snapshot",
		"application/octet-stream", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("snapshot of a stopped instance must be refused with 400, got %d; body=%s",
			resp.StatusCode, body)
	}
}
