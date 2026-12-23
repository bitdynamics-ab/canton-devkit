package localnetconfig

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

func compiledSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(JSONSchema()))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(SchemaURL, doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile(SchemaURL)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func schemaErr(t *testing.T, s *jsonschema.Schema, src []byte) error {
	t.Helper()
	var doc any
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return err
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return s.Validate(inst)
}

func loaderIssues(src []byte) []Issue {
	f, issues := Parse(src)
	if f == nil || HasErrors(issues) {
		return issues
	}
	if f.SpliceVersion == "" {
		f.SpliceVersion = qualificationTargets[0]
	}
	return append(issues, Validate(f, ValidateEnv{})...)
}

var schemaParityCases = []struct {
	name  string
	src   string
	valid bool
}{
	{"version 1", "version: 1\n", true},
	{"version string 1.0", "version: '1.0'\n", true},
	{"version float 1.0", "version: 1.0\n", true},
	{"validator count", "version: 1\nvalidators: 3\n", true},
	{"base port", "version: 1\nbasePort: 6000\n", true},
	{"full file", "version: 1\nname: lab\nspliceVersion: 0.10.2\nbasePort: 6000\ndedicatedSynchronizers: {s1: {alias: private}}\n" +
		"validators:\n  - {name: trader, synchronizers: [{name: s1, priority: 2}], parties: [{hint: alice, amulets: '10.5'}], users: [{id: ops, primaryParty: alice, rights: [CanReadAsAnyParty]}]}\n" +
		"sv: {synchronizers: [{name: s1}]}\npackages: [{dar: a.dar, uploadTo: [trader], vet: {s1: [trader]}}]\n", true},
	{"missing version", "validators: 2\n", false},
	{"version 2", "version: 2\n", false},
	{"quoted version 1", "version: '1'\n", false},
	{"version 1.1", "version: '1.1'\n", false},
	{"version bool", "version: true\n", false},
	{"unknown key", "version: 1\nnetworks: {}\n", false},
	{"zero validators", "version: 1\nvalidators: 0\n", false},
	{"too many validators", "version: 1\nvalidators: 11\n", false},
	{"empty validator list", "version: 1\nvalidators: []\n", false},
	{"base port low", "version: 1\nbasePort: 80\n", false},
	{"base port high", "version: 1\nbasePort: 60001\n", false},
	{"uppercase validator", "version: 1\nvalidators: [{name: App}]\n", false},
	{"long validator name", "version: 1\nvalidators: [{name: abcdefghijklm}]\n", false},
	{"validator named sv", "version: 1\nvalidators: [{name: sv}]\n", false},
	{"empty validator name", "version: 1\nvalidators: [{name: }]\n", false},
	{"empty validator item", "version: 1\nvalidators: [~]\n", false},
	{"empty remote host", "version: 1\nremote: {host: '', user: ubuntu}\n", false},
	{"validator named after a Splice node", "version: 1\nvalidators: [{name: mediator}]\n", false},
	{"validator named like a Canton console name", "version: 1\nvalidators: [{name: participants}]\n", false},
	{"empty dar path", "version: 1\npackages: [{dar: ''}]\n", false},
	{"empty project path", "version: 1\npackages: [{project: ''}]\n", false},
	{"alias app", "version: 1\ndedicatedSynchronizers: {s1: {alias: app}}\n", false},
	{"dar and project", "version: 1\npackages: [{dar: a.dar, project: .}]\n", false},
	{"neither dar nor project", "version: 1\npackages: [{name: a}]\n", false},
	{"misspelt packages keyword", "version: 1\npackages: projects\n", false},
	{"no packages", "version: 1\npackages: []\n", true},
	{"uppercase synchronizer", "version: 1\ndedicatedSynchronizers: {S1: {}}\n", false},
	{"remote port", "version: 1\nremote: {host: vps, user: ubuntu, port: 70000}\n", false},
	{"both version keys", "version: 1\nsplice: 0.10.2\nspliceVersion: 0.10.2\n", false},
	{"not a release", "version: 1\nspliceVersion: latest\n", false},
	{"negative amulets", "version: 1\nvalidators: [{name: a, parties: [{hint: p, amulets: -1}]}]\n", false},
	{"unknown right", "version: 1\nvalidators: [{name: a, users: [{id: ops, rights: [Admin]}]}]\n", false},
	{"priority range", "version: 1\ndedicatedSynchronizers: {s1: {}}\nvalidators: [{name: a, synchronizers: [{name: s1, priority: 1001}]}]\n", false},
}

var loaderOnlyCases = []struct {
	name string
	src  string
}{
	{"duplicate validator", "version: 1\nvalidators: [{name: a}, {name: a}]\n"},
	{"validator named after a synchronizer's node", "version: 1\ndedicatedSynchronizers: {s1: {}}\nvalidators: [{name: s1-sequencer}]\n"},
	{"same project twice", "version: 1\npackages: [{project: app}, {project: app}]\n"},
	{"unknown synchronizer", "version: 1\nvalidators: [{name: a, synchronizers: [{name: s1}]}]\n"},
	{"unsupported Splice line", "version: 1\nspliceVersion: 0.8.4\n"},
	{"unknown upload target", "version: 1\npackages: [{dar: a.dar, uploadTo: [nobody]}]\n"},
	{"packages keyword without a Daml project", "version: 1\npackages: project\n"},
}

func TestSchemaAndLoaderAgree(t *testing.T) {
	s := compiledSchema(t)
	for _, tc := range schemaParityCases {
		t.Run(tc.name, func(t *testing.T) {
			schema := schemaErr(t, s, []byte(tc.src))
			loader := loaderIssues([]byte(tc.src))
			if (schema == nil) != tc.valid {
				t.Errorf("schema valid = %v, want %v: %v", schema == nil, tc.valid, schema)
			}
			if !HasErrors(loader) != tc.valid {
				t.Errorf("loader valid = %v, want %v: %v", !HasErrors(loader), tc.valid, issueLines(loader))
			}
		})
	}
}

func TestSchemaAcceptsWhatOnlyTheLoaderCanReject(t *testing.T) {
	s := compiledSchema(t)
	for _, tc := range loaderOnlyCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := schemaErr(t, s, []byte(tc.src)); err != nil {
				t.Errorf("schema rejects it: %v", err)
			}
			if !HasErrors(loaderIssues([]byte(tc.src))) {
				t.Error("loader accepts it")
			}
		})
	}
}

func TestSchemaAndLoaderAgreeOnFixtures(t *testing.T) {
	s := compiledSchema(t)
	files, err := filepath.Glob(filepath.Join("testdata", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("fixtures: %v %v", files, err)
	}
	loaderOnly := map[string]bool{"hyphenated-keys-splice-0.8.yaml": true}
	for _, name := range builtinNames {
		data, _ := InitYAML(name)
		if err := schemaErr(t, s, data); err != nil || HasErrors(loaderIssues(data)) {
			t.Errorf("built-in %s: schema %v, loader %v", name, err, issueLines(loaderIssues(data)))
		}
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			schema := schemaErr(t, s, data) == nil
			loader := !HasErrors(loaderIssues(data))
			if loaderOnly[filepath.Base(file)] {
				if !schema || loader {
					t.Errorf("schema valid = %v, loader valid = %v; want schema only", schema, loader)
				}
				return
			}
			if schema != loader {
				t.Errorf("schema valid = %v, loader valid = %v: %v", schema, loader, issueLines(loaderIssues(data)))
			}
		})
	}
}
