package snapshotfile

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestShellArgument_QuotesOnlyWhatTheShellWouldChange(t *testing.T) {
	for _, tc := range []struct{ goos, path, want string }{
		{"linux", "/backups/ci-main_2026.tgz", "/backups/ci-main_2026.tgz"},
		{"linux", "/Benutzer/jürgen/ci.tgz", "/Benutzer/jürgen/ci.tgz"},
		{"linux", "/backups/my snaps/ci.tgz", "'/backups/my snaps/ci.tgz'"},
		{"linux", "it's.tgz", `'it'\''s.tgz'`},
		{"linux", "$HOME;ls.tgz", "'$HOME;ls.tgz'"},
		{"linux", "~/ci.tgz", "'~/ci.tgz'"},
		{"windows", `C:\snaps\ci.tgz`, `C:\snaps\ci.tgz`},
		{"windows", `C:\RUNNER~1\ci.tgz`, `C:\RUNNER~1\ci.tgz`},
		{"windows", `C:\my snaps\ci.tgz`, `"C:\my snaps\ci.tgz"`},
	} {
		got := shellArgument(tc.goos, tc.path)
		if got != tc.want {
			t.Errorf("%s: %q becomes %s, want %s", tc.goos, tc.path, got, tc.want)
		}
		if tc.goos == "windows" || runtime.GOOS == "windows" {
			continue
		}
		if read, err := exec.Command("sh", "-c", "printf %s "+got).Output(); err != nil || string(read) != tc.path {
			t.Errorf("the shell reads %s as %q, %v", got, read, err)
		}
	}
}

func TestSource_NeverNamesTheTemporaryPathOfAnUpload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gone.tgz")
	upload := Source{Path: path, Uploaded: true}
	if upload.String() != "the uploaded file" || upload.Argument() != "<file>" {
		t.Errorf("an upload is %s and %s", upload, upload.Argument())
	}
	if _, err := Open(upload); err == nil || strings.Contains(err.Error(), path) || !strings.HasPrefix(err.Error(), "open the uploaded file: ") {
		t.Errorf("err = %v", err)
	}
	if _, err := Open(Source{Path: path}); err == nil || strings.Count(err.Error(), path) != 1 {
		t.Errorf("err = %v, want the path once", err)
	}
}
