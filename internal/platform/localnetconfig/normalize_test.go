package localnetconfig

import (
	"path/filepath"
	"reflect"
	"testing"
)

func validatorNames(f *File) []string {
	var out []string
	for _, v := range f.Validators.List {
		out = append(out, v.Name)
	}
	return out
}

func TestNormalizeExpandsValidators(t *testing.T) {
	for src, want := range map[string][]string{
		"version: 1\nvalidators: 3\n":                      {"validator-1", "validator-2", "validator-3"},
		"version: 1\n":                                     {AppProvider, AppUser},
		"version: 1\nvalidators: [{name: a}, {name: b}]\n": {"a", "b"},
	} {
		n := Normalize(parseOK(t, src))
		if got := validatorNames(n); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: validators = %v, want %v", src, got, want)
		}
		if n.Validators.count || n.Validators.Count != 0 {
			t.Errorf("%q: normalized validators keep the count form: %+v", src, n.Validators)
		}
	}
}

func TestNormalizeFillsDefaults(t *testing.T) {
	f := parseOK(t, `version: 1
dedicatedSynchronizers: {s1: {}, s2: {alias: second}}
sv: {synchronizers: [{name: s2}]}
validators:
  - name: provider
    synchronizers: [{name: s1, priority: 10}, {name: s2}]
    users: [{id: ops, parties: [{hint: a}, {hint: b, rights: [CanReadAs]}]}]
  - name: trader
    synchronizers: [{name: s1}]
packages:
  - project: .
  - dar: deps/token-standard.dar
    uploadTo: [trader, sv]
  - name: settle
    dar: settle.dar
    vet: {s1: [provider], global: []}
`)
	n := Normalize(f)
	if got := []string{n.DedicatedSynchronizers[0].Alias, n.DedicatedSynchronizers[1].Alias}; !reflect.DeepEqual(got, []string{"s1", "second"}) {
		t.Errorf("aliases = %v", got)
	}
	provider := n.Validators.List[0]
	if *provider.Synchronizers[0].Priority != 10 || *provider.Synchronizers[1].Priority != 0 || *n.SV.Synchronizers[0].Priority != 0 {
		t.Errorf("priorities not defaulted to 0")
	}
	if got := provider.Users[0].Parties; !reflect.DeepEqual(got[0].Rights, []PartyRight{PartyRightCanActAs}) || !reflect.DeepEqual(got[1].Rights, []PartyRight{PartyRightCanReadAs}) {
		t.Errorf("user party rights = %+v", got)
	}
	want := []Package{
		{Project: ".", UploadTo: []string{"provider", "trader"}, Vet: map[string][]string{
			"global": {"provider", "trader"}, "s1": {"provider", "trader"}, "s2": {"provider"},
		}},
		{Name: "token-standard", DAR: "deps/token-standard.dar", UploadTo: []string{"trader", "sv"}, Vet: map[string][]string{
			"global": {"trader", "sv"}, "s1": {"trader"}, "s2": {"sv"},
		}},
		{Name: "settle", DAR: "settle.dar", UploadTo: []string{"provider", "trader"}, Vet: map[string][]string{
			"global": {}, "s1": {"provider"}, "s2": {"provider"},
		}},
	}
	if !reflect.DeepEqual(n.Packages.List, want) {
		t.Errorf("packages =\n%+v\nwant\n%+v", n.Packages.List, want)
	}
}

func TestNormalizeLeavesItsInputAlone(t *testing.T) {
	f := parseOK(t, "version: 1\nvalidators: [{name: a, synchronizers: [{name: s1}], users: [{id: u, parties: [{hint: p}]}]}]\ndedicatedSynchronizers: {s1: {}}\npackages: [{dar: a.dar, vet: {s1: [a]}}]\n")
	Normalize(f)
	v := f.Validators.List[0]
	if v.Synchronizers[0].Priority != nil || v.Users[0].Parties[0].Rights != nil || f.DedicatedSynchronizers[0].Alias != "" {
		t.Errorf("validator changed: %+v", v)
	}
	if p := f.Packages.List[0]; p.Name != "" || p.UploadTo != nil || len(p.Vet) != 1 {
		t.Errorf("package changed: %+v", p)
	}
}

func TestBuiltins(t *testing.T) {
	if got := Builtins(); !reflect.DeepEqual(got, []string{"default", "multi-sync"}) {
		t.Fatalf("Builtins() = %v", got)
	}
	for name, want := range map[string]struct {
		validators []string
		syncs      int
	}{
		"default":    {[]string{AppProvider, AppUser}, 0},
		"multi-sync": {[]string{AppProvider, AppUser}, 1},
	} {
		data, err := BuiltinYAML(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, issues := Parse(data); len(issues) != 0 {
			t.Errorf("%s: %v", name, issues)
		}
		f, err := Builtin(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if issues := Validate(f, ValidateEnv{}); len(issues) != 0 {
			t.Errorf("%s: %v", name, issues)
		}
		n := Normalize(f)
		if got := validatorNames(n); !reflect.DeepEqual(got, want.validators) || len(n.DedicatedSynchronizers) != want.syncs {
			t.Errorf("%s: validators %v, synchronizers %v", name, got, n.DedicatedSynchronizers)
		}
	}
	multi, _ := Builtin("multi-sync")
	for _, v := range multi.Validators.List {
		if len(v.Synchronizers) != 1 || v.Synchronizers[0].Name != AppSynchronizer {
			t.Errorf("multi-sync: %s connects to %+v", v.Name, v.Synchronizers)
		}
	}
	if _, err := Builtin("tiny"); err == nil {
		t.Error("an unknown built-in loaded")
	}
	if _, err := BuiltinYAML("../load.go"); err == nil {
		t.Error("BuiltinYAML read outside the built-ins")
	}
}

func TestBuiltinsMatchTheirFixtureShape(t *testing.T) {
	data, err := BuiltinYAML("multi-sync")
	if err != nil {
		t.Fatal(err)
	}
	f, issues := Parse(data)
	g, gIssues, err := Load(filepath.Join("builtin", "multi-sync.yaml"))
	if err != nil || len(issues)+len(gIssues) != 0 || !reflect.DeepEqual(f.Validators, g.Validators) {
		t.Errorf("embedded and on-disk built-ins differ: %v %v %v", issues, gIssues, err)
	}
}
