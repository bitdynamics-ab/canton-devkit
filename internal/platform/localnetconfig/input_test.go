package localnetconfig

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReadInputPrefersAFileOverABuiltin(t *testing.T) {
	t.Chdir(t.TempDir())
	cwd, _ := os.Getwd()

	in, err := ReadInput("multi-sync")
	want, _ := BuiltinYAML("multi-sync")
	if err != nil || in.Builtin != "multi-sync" || in.Dirs != nil || string(in.YAML) != string(want) {
		t.Fatalf("built-in input = %+v, %v", in, err)
	}

	writeFile(t, filepath.Join(cwd, "multi-sync"), "version: 1\n")
	in, err = ReadInput("multi-sync")
	if err != nil || in.Builtin != "" || in.Source != filepath.Join(cwd, "multi-sync") || string(in.YAML) != "version: 1\n" {
		t.Errorf("a file named like a built-in = %+v, %v", in, err)
	}

	if err := os.Mkdir("default", 0o755); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"default", "missing.yaml"} {
		if in, err := ReadInput(arg); err == nil || !strings.Contains(err.Error(), "read the LocalNet config file") {
			t.Errorf("ReadInput(%s) = %+v, %v", arg, in, err)
		}
	}
}

func TestReadInputLooksNextToTheFileFirst(t *testing.T) {
	t.Chdir(t.TempDir())
	cwd, _ := os.Getwd()
	file := filepath.Join(t.TempDir(), "lab", "localnet.yaml")
	writeFile(t, file, "version: 1\n")
	in, err := ReadInput(file)
	if err != nil || !slices.Equal(in.Dirs, []string{filepath.Dir(file), cwd}) {
		t.Errorf("input = %+v, %v", in, err)
	}
}

func TestInstanceName(t *testing.T) {
	for yaml, want := range map[string]string{
		"version: 1\nname: trading\n":  "trading",
		"version: 1\n":                 "",
		"version: 1\nname: Bad_Name\n": "",
		"version: [":                   "",
	} {
		if got := InstanceName([]byte(yaml)); got != want {
			t.Errorf("InstanceName(%q) = %q, want %q", yaml, got, want)
		}
	}
}
