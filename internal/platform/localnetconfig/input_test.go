package localnetconfig

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReadInputTakesFilesAndBuiltins(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	in, err := ReadInput("multi-sync")
	if err != nil || in.Source != BuiltinSource+"multi-sync" || in.Dirs != nil {
		t.Fatalf("builtin input = %+v, %v", in, err)
	}
	if want, _ := BuiltinYAML("multi-sync"); string(in.YAML) != string(want) {
		t.Errorf("builtin YAML = %q", in.YAML)
	}

	if err := os.WriteFile("multi-sync", []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cwd, _ := os.Getwd()
	in, err = ReadInput("multi-sync")
	if err != nil || in.Source != filepath.Join(cwd, "multi-sync") || string(in.YAML) != "version: 1\n" || !slices.Equal(in.Dirs, []string{cwd}) {
		t.Errorf("a file named like a builtin = %+v, %v", in, err)
	}

	if _, err := ReadInput("missing.yaml"); err == nil || !strings.Contains(err.Error(), "read the LocalNet config") {
		t.Errorf("missing file err = %v", err)
	}
}

func TestReadInputLooksNextToTheFileFirst(t *testing.T) {
	t.Chdir(t.TempDir())
	cwd, _ := os.Getwd()
	file := filepath.Join(t.TempDir(), "lab", "localnet.yaml")
	writeFile(t, file, "version: 1\n")
	in, err := ReadInput(file)
	if err != nil || !slices.Equal(in.Dirs, []string{filepath.Dir(file), cwd}) {
		t.Errorf("dirs = %+v, %v", in, err)
	}
}

func TestBuiltinNamedKnowsBothFormsOfABuiltin(t *testing.T) {
	for _, name := range Builtins() {
		raw, _ := BuiltinYAML(name)
		listed, _ := InitYAML(name)
		for _, data := range [][]byte{raw, listed} {
			if got, ok := BuiltinNamed(data); !ok || got != name {
				t.Errorf("BuiltinNamed(%s) = %q, %v", name, got, ok)
			}
			if got, ok := BuiltinNamed(append(data, "# mine\n"...)); ok {
				t.Errorf("an edited %s counts as the built-in %q", name, got)
			}
		}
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
