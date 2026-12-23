package config

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func TestValidate_InvalidFilesMatchGoldenOutput(t *testing.T) {
	dir, err := filepath.Abs(filepath.Join("testdata", "invalid"))
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no invalid LocalNet config files in %s: %v", dir, err)
	}
	t.Chdir(dir)
	srv := newServer(t)
	for _, path := range files {
		name := filepath.Base(path)
		for format, ext := range map[string]string{"text": ".txt", "json": ".json"} {
			t.Run(name+"/"+format, func(t *testing.T) {
				code, out, errw := runCLI(t, "validate", "--format", format, name)
				if code != 1 || errw != "" {
					t.Fatalf("exit %d, stderr %q, want exit 1 and no stderr", code, errw)
				}
				golden := strings.TrimSuffix(name, ".yaml") + ext
				if os.Getenv("DEVKIT_UPDATE_GOLDEN") == "1" {
					if err := os.WriteFile(golden, []byte(out), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				want, err := os.ReadFile(golden)
				if err != nil {
					t.Fatal(err)
				}
				if out != string(want) {
					t.Errorf("output differs from testdata/invalid/%s; regenerate with DEVKIT_UPDATE_GOLDEN=1 go test ./internal/features/config -run TestValidate_InvalidFilesMatchGoldenOutput\ngot:\n%s\nwant:\n%s", golden, out, want)
				}
			})
		}
		t.Run(name+"/http", func(t *testing.T) {
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := json.Marshal(types.LocalNetConfigValidateRequest{YAML: string(src), BaseDir: dir})
			status, resp := postValidate(t, srv, string(body))
			want, err := os.ReadFile(strings.TrimSuffix(name, ".yaml") + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var got, wantCompact bytes.Buffer
			if err := json.Compact(&got, resp); err != nil {
				t.Fatal(err)
			}
			if err := json.Compact(&wantCompact, want); err != nil {
				t.Fatal(err)
			}
			if status != http.StatusOK || got.String() != wantCompact.String() {
				t.Errorf("POST /api/config/validate = %d\n%s\nwant the JSON golden\n%s", status, resp, want)
			}
		})
	}
}
