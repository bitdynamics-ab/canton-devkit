package snapshotfile

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type uploadPart struct{ field, filename, body string }

func uploadRequest(t *testing.T, parts ...uploadPart) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, p := range parts {
		if p.filename == "" {
			if err := mw.WriteField(p.field, p.body); err != nil {
				t.Fatal(err)
			}
			continue
		}
		fw, err := mw.CreateFormFile(p.field, p.filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write([]byte(p.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	return r
}

func TestUpload_SpoolsTheArchiveOrAnswersWithAnError(t *testing.T) {
	const archive = "archive bytes"
	for _, tc := range []struct {
		name       string
		parts      []uploadPart
		maxBytes   int64
		wantStatus int
		wantBody   string
	}{
		{name: "file field", parts: []uploadPart{{"name", "", " ci-2 "}, {"file", "a.tgz", archive}}},
		{name: "from field", parts: []uploadPart{{"name", "", "ci-2"}, {"from", "a.tgz", archive}}},
		{name: "no name", parts: []uploadPart{{"file", "a.tgz", archive}},
			wantStatus: http.StatusBadRequest, wantBody: "invalid instance name"},
		{name: "no file", parts: []uploadPart{{"name", "", "ci-2"}},
			wantStatus: http.StatusBadRequest, wantBody: "missing snapshot upload"},
		{name: "empty file", parts: []uploadPart{{"name", "", "ci-2"}, {"file", "a.tgz", ""}},
			wantStatus: http.StatusBadRequest, wantBody: "file is empty"},
		{name: "body over the limit", parts: []uploadPart{{"name", "", "ci-2"}, {"file", "a.tgz", strings.Repeat("x", 3<<20)}}, maxBytes: 2 << 20,
			wantStatus: http.StatusRequestEntityTooLarge, wantBody: "Max upload is 2 MiB."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			t.Setenv("TMP", tmp)
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			limit := tc.maxBytes
			if limit == 0 {
				limit = MaxUpload
			}
			w, r := httptest.NewRecorder(), uploadRequest(t, tc.parts...)
			name, ok := ParseUpload(w, r, limit)
			var src Source
			if ok {
				src, ok = SpoolUpload(w, r, limit)
			}
			if ok != (tc.wantStatus == 0) {
				t.Fatalf("ok = %v, status %d: %s", ok, w.Code, w.Body)
			}
			left, err := os.ReadDir(tmp)
			if err != nil {
				t.Fatal(err)
			}
			if !ok {
				if w.Code != tc.wantStatus || !strings.Contains(w.Body.String(), tc.wantBody) {
					t.Errorf("status %d: %s", w.Code, w.Body)
				}
				if len(left) != 0 {
					t.Errorf("a refused upload left %v", left)
				}
				return
			}
			if body, err := os.ReadFile(src.Path); err != nil || string(body) != archive || name != "ci-2" || !src.Uploaded {
				t.Errorf("name %q, archive %q, uploaded %v, %v", name, body, src.Uploaded, err)
			}
			if len(left) != 1 || left[0].Name() != filepath.Base(src.Path) {
				t.Errorf("temp files %v, want only %s", left, src.Path)
			}
		})
	}
}

func TestSpoolToTemp_RemovesAFileOverTheLimit(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	r := uploadRequest(t, uploadPart{"file", "a.tgz", "12345"})
	file, _, err := r.FormFile("file")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if path, err := spoolToTemp(file, 4); err == nil || path != "" {
		t.Errorf("path %q, err %v", path, err)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

func TestParseUpload_AnswersAnUnwritableTempFolderAsAServerError(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	t.Setenv("TMPDIR", missing)
	t.Setenv("TMP", missing)
	w := httptest.NewRecorder()
	r := uploadRequest(t, uploadPart{"name", "", "ci-2"}, uploadPart{"file", "a.tgz", strings.Repeat("x", 33<<20)})
	if _, ok := ParseUpload(w, r, MaxUpload); ok || w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "spool upload") {
		t.Errorf("ok = %v, status %d: %s", ok, w.Code, w.Body)
	}
}
