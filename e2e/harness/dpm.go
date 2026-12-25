package harness

import (
	"os"
	"path/filepath"
	"strings"
)

const envComponent = "DEVKIT_E2E_COMPONENT"

func (h *Harness) DPM(dir string, args ...string) *Result {
	h.Helper()
	call := &Call{}
	if args[0] == "localnet" {
		item, err := h.surface.Command(args)
		h.Must(err)
		call = h.record(item)
	}
	r := h.run("dpm", dir, h.env, args)
	r.Call = call
	if r.ExitCode != 0 {
		h.Fatalf("dpm %s: exit %d\nstdout:\n%s\nstderr:\n%s",
			strings.Join(args, " "), r.ExitCode, r.Stdout, r.Stderr)
	}
	return r
}

func (h *Harness) DPMComponent() string {
	h.Helper()
	template, err := os.ReadFile(os.Getenv(envComponent))
	h.Must(err)
	manifest := strings.ReplaceAll(string(template), "@@BINARY_PATH@@", "bin/canton-devkit")
	binary, err := os.ReadFile(h.bin)
	h.Must(err)
	dir := h.TempDir()
	h.Must(os.Mkdir(filepath.Join(dir, "bin"), 0o755))
	h.Must(os.WriteFile(filepath.Join(dir, "bin", "canton-devkit"), binary, 0o755))
	h.Must(os.WriteFile(filepath.Join(dir, "component.yaml"), []byte(manifest), 0o644))
	return dir
}
