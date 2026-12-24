package snapshot

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
)

func archiveOf(t *testing.T, version string, change func(*types.Snapshot)) string {
	t.Helper()
	dump := []byte("-- dump\n")
	header := validHeader("demo", version, dump)
	if change != nil {
		change(&header)
	}
	src := filepath.Join(t.TempDir(), "demo.tgz")
	writeArchive(t, src, header, stateFor(t, "demo", version), dump)
	return src
}

func postRestore(t *testing.T, srv *httptest.Server, name, src string) (int, string) {
	t.Helper()
	resp, err := http.DefaultClient.Do(restoreRequest(t, t.Context(), srv, name, src))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func restoreRequest(t *testing.T, ctx context.Context, srv *httptest.Server, name, src string) *http.Request {
	t.Helper()
	archive, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	if err := mw.WriteField("name", name); err != nil {
		t.Fatal(err)
	}
	part, err := mw.CreateFormFile("file", "demo.tgz")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(archive); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/instances/restore", &form)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

type archiverWithoutClient struct {
	*fakeArchiver
	leave     func()
	cancelled bool
	left      time.Duration
}

func (a *archiverWithoutClient) RestoreInto(ctx context.Context, image, volume, dataMount, user string, r io.Reader) error {
	deadline, _ := ctx.Deadline()
	a.left = time.Until(deadline)
	a.leave()
	select {
	case <-ctx.Done():
		a.cancelled = true
	case <-time.After(500 * time.Millisecond):
	}
	return a.fakeArchiver.RestoreInto(ctx, image, volume, dataMount, user, r)
}

func TestRestoreRoute_GoesOnWithoutTheClient(t *testing.T) {
	isolate(t)
	seedInstance(t, "demo", "0.10.6", registry.StatusStopped)
	ctx, leave := context.WithCancel(t.Context())
	fake := &archiverWithoutClient{fakeArchiver: &fakeArchiver{}, leave: leave}
	installFake(t, fake.fakeArchiver)
	archiver = fake
	deps, done := registryDeps(), make(chan error, 1)
	register := deps.RestoreState
	deps.RestoreState = func(name string, restore func(func() error) (*registry.State, *snapshotfile.ConfigFiles, error)) error {
		err := register(name, restore)
		done <- err
		return err
	}
	srv, _ := snapshotMuxWithHub(t, deps)
	if resp, err := http.DefaultClient.Do(restoreRequest(t, ctx, srv, "demo", archiveOf(t, "0.10.6", nil))); !errors.Is(err, context.Canceled) {
		if err == nil {
			_ = resp.Body.Close()
		}
		t.Fatalf("err = %v, want the client to be gone", err)
	}
	if err := <-done; err != nil || fake.cancelled {
		t.Errorf("err = %v, cancelled %v", err, fake.cancelled)
	}
	if fake.left < 2*time.Hour {
		t.Errorf("a load is stopped after %s", fake.left)
	}
	if readState(t, "demo").RestorePending || fake.RestoredVolume == "" {
		t.Error("the restore did not finish")
	}
}

func TestRestore_AnUploadIsNeverNamedByItsTemporaryPath(t *testing.T) {
	other := archiveOf(t, "0.10.6", func(h *types.Snapshot) { h.Fingerprint = "sha256:00" })
	notAnArchive := filepath.Join(t.TempDir(), "notes.tgz")
	if err := os.WriteFile(notAnArchive, []byte("notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, src string
		status    int
		want      string
	}{
		{"restored", archiveOf(t, "0.10.6", nil), http.StatusOK, `Restored \"demo\" from the uploaded file`},
		{"another topology", other, http.StatusBadRequest, `Pass --force to override; \"demo\" then has the topology and the LocalNet config of the snapshot`},
		{"not an archive", notAnArchive, http.StatusBadRequest, "gzip the uploaded file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			t.Setenv("TMP", tmp)
			seedInstance(t, "demo", "0.10.6", registry.StatusStopped)
			installFake(t, &fakeArchiver{})
			srv, hub := snapshotMuxWithHub(t, registryDeps())
			ch, cancel := hub.Subscribe(progress.TopicFor("demo"))
			defer cancel()
			status, body := postRestore(t, srv, "demo", tc.src)
			var events strings.Builder
			for len(ch) > 0 {
				events.Write((<-ch).Data)
			}
			if status != tc.status || !strings.Contains(events.String(), tc.want) {
				t.Errorf("status %d, events %s; want %d with %q", status, events.String(), tc.status, tc.want)
			}
			for _, shown := range []string{body, events.String()} {
				if strings.Contains(shown, "dpm-restore-") || strings.Contains(shown, tmp) {
					t.Errorf("the temporary path is shown: %s", shown)
				}
			}
		})
	}
}

func TestSnapshot_QuotesThePathInTheCommandItNames(t *testing.T) {
	isolate(t)
	seedInstance(t, "demo", "0.10.6", registry.StatusRunning)
	installFake(t, &fakeArchiver{})
	dir := filepath.Join(t.TempDir(), "my snaps")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "demo.tgz")
	var out, errBuf bytes.Buffer
	if code := runSnapshot(t.Context(), &out, &errBuf, "demo", dst); code != exitcode.ExitSuccess {
		t.Fatalf("code = %d, stderr = %q", code, errBuf.String())
	}
	quoted := "'" + dst + "'"
	if os.PathSeparator == '\\' {
		quoted = `"` + dst + `"`
	}
	if want := "localnet restore demo --from " + quoted; !strings.Contains(out.String(), want) {
		t.Errorf("stdout = %q, want %q", out.String(), want)
	}
}
