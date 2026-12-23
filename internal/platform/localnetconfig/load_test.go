package localnetconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func parseOK(t *testing.T, src string) *File {
	t.Helper()
	f, issues := Parse([]byte(src))
	if len(issues) != 0 {
		t.Fatalf("issues: %v", issues)
	}
	return f
}

func issueLines(issues []Issue) []string {
	out := make([]string, len(issues))
	for i, is := range issues {
		out[i] = string(is.Severity) + " " + is.String()
	}
	return out
}

func assertIssues(t *testing.T, issues []Issue, want ...string) {
	t.Helper()
	if got := issueLines(issues); !reflect.DeepEqual(got, want) {
		t.Errorf("issues:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestParseReadsEveryKey(t *testing.T) {
	f := parseOK(t, `version: 1
name: dvp-lab
spliceVersion: 0.10.4
basePort: 6000
auth: {mode: unsafe-hs256}
dedicatedSynchronizers:
  private-sync-1: {}
  settlement: {alias: settle}
sv:
  synchronizers: [{name: settlement}]
validators:
  - name: provider
    synchronizers: [{name: private-sync-1, priority: 10}]
    parties: [{hint: issuer, amulets: 1000.5}]
    users:
      - id: issuer-app
        primaryParty: issuer
        rights: [CanActAs, CanReadAs]
        parties: [{hint: treasury, rights: [CanReadAs]}]
packages:
  - project: .
    vet: {private-sync-1: [provider]}
  - name: token
    dar: deps/token-standard.dar
    uploadTo: [provider]
remote: {host: 203.0.113.10, user: ubuntu, identityFile: ~/.ssh/id_ed25519, port: 2222}
`)
	ten := 10
	want := &File{
		Version:       1,
		Name:          "dvp-lab",
		SpliceVersion: "0.10.4",
		BasePort:      6000,
		Auth:          &Auth{Mode: AuthUnsafeHS256},
		DedicatedSynchronizers: DedicatedSynchronizers{
			{Name: "private-sync-1"},
			{Name: "settlement", Alias: "settle"},
		},
		SV: &SVConfig{Synchronizers: []Connection{{Name: "settlement"}}},
		Validators: Validators{List: []Validator{{
			Name:          "provider",
			Synchronizers: []Connection{{Name: "private-sync-1", Priority: &ten}},
			Parties:       []Party{{Hint: "issuer", Amulets: "1000.5"}},
			Users: []User{{
				ID:           "issuer-app",
				PrimaryParty: "issuer",
				Rights:       []Right{RightCanActAs, RightCanReadAs},
				Parties:      []UserParty{{Hint: "treasury", Rights: []PartyRight{PartyRightCanReadAs}}},
			}},
		}}},
		Packages: Packages{set: true, List: []Package{
			{Project: ".", Vet: map[string][]string{"private-sync-1": {"provider"}}},
			{Name: "token", DAR: "deps/token-standard.dar", UploadTo: []string{"provider"}},
		}},
		Remote: &Remote{Host: "203.0.113.10", User: "ubuntu", IdentityFile: "~/.ssh/id_ed25519", Port: 2222},
	}
	f.positions = nil
	if !reflect.DeepEqual(f, want) {
		t.Errorf("parsed\n%+v\nwant\n%+v", f, want)
	}
}

func TestParseReportsUnknownKeysWithPositionAndSuggestion(t *testing.T) {
	_, issues := Parse([]byte(`version: 1
basport: 7000
validators:
  - name: provider
    partys: []
    parties: [{hint: a, dispalyName: x}]
packages:
  - dar: a.dar
    upload: []
    frobnicate: 1
`))
	assertIssues(t, issues,
		`error 2:1: basport: unknown key (did you mean "basePort"?)`,
		`error 5:5: validators[0].partys: unknown key (did you mean "parties"?)`,
		`error 6:25: validators[0].parties[0].dispalyName: unknown key (did you mean "displayName"?)`,
		`error 9:5: packages[0].upload: unknown key (did you mean "uploadTo"?)`,
		`error 10:5: packages[0].frobnicate: unknown key`,
	)
}

func TestParseAcceptsAliasesButNotBothForms(t *testing.T) {
	f := parseOK(t, "version: 1\nsplice: 0.10.4\ndedicated-synchronizers: {s1: {}}\n")
	if f.SpliceVersion != "0.10.4" || len(f.DedicatedSynchronizers) != 1 || f.DedicatedSynchronizers[0].Name != "s1" {
		t.Errorf("aliases not normalised: %+v", f)
	}
	_, issues := Parse([]byte("version: 1\nspliceVersion: 0.10.4\nsplice: 0.10.3\n"))
	assertIssues(t, issues, "error 3:1: splice: set either spliceVersion or splice, not both")
}

func TestParseReportsDuplicateAndMergeKeys(t *testing.T) {
	_, issues := Parse([]byte("version: 1\nbasePort: 6000\nbasePort: 7000\nanchors: &b {name: a}\n"))
	assertIssues(t, issues,
		"error 3:1: basePort: duplicate key (first set on line 2)",
		"error 4:1: anchors: unknown key",
	)
	_, issues = Parse([]byte("version: 1\nvalidators:\n  - &v {name: a}\n  - <<: *v\n    name: b\n"))
	assertIssues(t, issues, "error 4:5: validators[1].<<: YAML merge keys (<<) are not supported; write the keys out")
}

func TestParseFollowsAnchors(t *testing.T) {
	f := parseOK(t, "version: 1\nvalidators:\n  - name: a\n    synchronizers: &s [{name: s1}]\n  - name: b\n    synchronizers: *s\n")
	if got := f.Validators.List[1].Synchronizers; len(got) != 1 || got[0].Name != "s1" {
		t.Errorf("anchor not followed: %+v", got)
	}
}

func TestParseReportsTypeErrors(t *testing.T) {
	_, issues := Parse([]byte(`version: 1
basePort: abc
auth: [x]
validators: yes
packages: {dar: a.dar}
remote: {host: h, user: u, port: 1.5}
dedicatedSynchronizers: [s1]
sv: {synchronizers: [{name: [x]}]}
`))
	assertIssues(t, issues,
		`error 2:1: basePort: expected a whole number, got "abc"`,
		"error 3:1: auth: expected a map, got a list",
		`error 4:1: validators: expected a number of validators or a list of validators, got "yes"`,
		"error 5:1: packages: expected a list of packages, or \"project\" for the Daml project DevKit runs from, got a map",
		`error 6:28: remote.port: expected a whole number, got "1.5"`,
		"error 7:1: dedicatedSynchronizers: expected a map, got a list",
		"error 8:23: sv.synchronizers[0].name: expected a text value, got a list",
	)
}

func TestParseReportsMissingRequiredFields(t *testing.T) {
	_, issues := Parse([]byte("validators:\n  - parties: [{displayName: x}]\n    users: [{primaryParty: a, parties: [{}]}]\nremote: {}\n"))
	assertIssues(t, issues,
		"error 1:1: version: required",
		"error 2:5: validators[0].name: required",
		"error 2:15: validators[0].parties[0].hint: required",
		"error 3:13: validators[0].users[0].id: required",
		"error 3:41: validators[0].users[0].parties[0].hint: required",
		"error 4:1: remote.host: required",
		"error 4:1: remote.user: required",
	)
}

func TestParseReportsEmptyRequiredFields(t *testing.T) {
	_, issues := Parse([]byte(`version: 1
dedicatedSynchronizers: {s1: {}}
validators:
  - name:
    synchronizers: [{name: }]
    parties: [{hint: ""}]
    users: [{id: ~, parties: [{hint: }]}]
  -
remote: {host: , user: ""}
`))
	assertIssues(t, issues,
		"error 4:5: validators[0].name: must not be empty",
		"error 5:22: validators[0].synchronizers[0].name: must not be empty",
		"error 6:16: validators[0].parties[0].hint: must not be empty",
		"error 7:14: validators[0].users[0].id: must not be empty",
		"error 7:32: validators[0].users[0].parties[0].hint: must not be empty",
		"error 8:4: validators[1].name: required",
		"error 9:10: remote.host: must not be empty",
		"error 9:18: remote.user: must not be empty",
	)
}

func TestParseReadsOneDocument(t *testing.T) {
	for _, src := range []string{"---\nversion: 1\n", "version: 1\n---\n", "version: 1\n...\n"} {
		parseOK(t, src)
	}
	extra := "a LocalNet config file holds one YAML document, and another one starts here"
	for src, want := range map[string]string{
		"version: 1\n---\nvalidators: 2\n":      "error 3:1: " + extra,
		"version: 1\n---\n---\nvalidators: 2\n": "error 4:1: " + extra,
	} {
		_, issues := Parse([]byte(src))
		assertIssues(t, issues, want)
	}
	_, issues := Parse([]byte("version: 1\n---\nvalidators: [a\n"))
	if len(issues) != 1 || issues[0].Code != CodeSyntax {
		t.Errorf("syntax error in a second document: %v", issues)
	}
}

func TestParseVersionForms(t *testing.T) {
	cases := []struct {
		src  string
		want []string
	}{
		{"version: 1\n", nil},
		{"version: '1.0'\n", []string{`warning 1:1: version: "1.0" is read as version 1; write version: 1`}},
		{"version: 1.0\n", []string{`warning 1:1: version: "1.0" is read as version 1; write version: 1`}},
		{"version: 0x1\n", []string{`warning 1:1: version: "0x1" is read as version 1; write version: 1`}},
		{"version: '1'\n", []string{`error 1:1: version: "1" is quoted; write version: 1`}},
		{"version: '1.00'\n", []string{"error 1:1: version: unsupported LocalNet config version 1.00; this DevKit reads version 1"}},
		{"version: 2\n", []string{"error 1:1: version: unsupported LocalNet config version 2; this DevKit reads version 1"}},
		{"version: '2.0'\n", []string{"error 1:1: version: unsupported LocalNet config version 2.0; this DevKit reads version 1"}},
		{"version: [1]\n", []string{"error 1:1: version: expected the number 1, got a list"}},
		{"version:\n", []string{"error 1:1: version: expected the number 1, got an empty value"}},
	}
	for _, tc := range cases {
		f, issues := Parse([]byte(tc.src))
		if got := issueLines(issues); !reflect.DeepEqual(got, tc.want) && (len(got) != 0 || tc.want != nil) {
			t.Errorf("%q: issues %v, want %v", tc.src, got, tc.want)
		}
		if tc.want == nil || tc.want[0][0] == 'w' {
			if f.Version != 1 {
				t.Errorf("%q: version = %d", tc.src, f.Version)
			}
		}
	}
}

func TestParseReportsMoreTypeErrors(t *testing.T) {
	_, issues := Parse([]byte("version: 1\nvalidators: !!int many\ndedicatedSynchronizers:\npackages: [{dar: a.dar, vet: [x]}]\n"))
	assertIssues(t, issues,
		`error 2:1: validators: expected a number of validators or a list of validators, got "many"`,
		"error 4:25: packages[0].vet: expected a map, got a list",
	)
	_, issues = Parse([]byte{0xff, 0xfe})
	if len(issues) != 1 || issues[0].Code != CodeSyntax || issues[0].Line != 0 || strings.HasPrefix(issues[0].Message, "yaml:") {
		t.Errorf("invalid UTF-8: %v", issues)
	}
}

func TestParseValidatorsAsCountOrList(t *testing.T) {
	f := parseOK(t, "version: 1\nvalidators: 3\n")
	if !f.Validators.count || f.Validators.Count != 3 || f.Validators.List != nil {
		t.Errorf("count form: %+v", f.Validators)
	}
	f = parseOK(t, "version: 1\nvalidators: []\n")
	if f.Validators.count || f.Validators.List == nil || len(f.Validators.List) != 0 {
		t.Errorf("empty list form: %+v", f.Validators)
	}
	f = parseOK(t, "version: 1\nvalidators:\n")
	if f.Validators.count || f.Validators.List != nil {
		t.Errorf("null form: %+v", f.Validators)
	}
}

func TestParseKeepsScalarTextAsWritten(t *testing.T) {
	f := parseOK(t, "version: 1\nspliceVersion: 0.10\nvalidators: [{name: v1, parties: [{hint: '007', amulets: '12.50'}, {hint: b, amulets: 3}, {hint: c, amulets: }]}]\n")
	if f.SpliceVersion != "0.10" {
		t.Errorf("spliceVersion = %q", f.SpliceVersion)
	}
	if p := f.Validators.List[0].Parties; p[0].Hint != "007" || p[0].Amulets != "12.50" || p[1].Amulets != "3" || p[2].Amulets != "" {
		t.Errorf("parties = %+v", p)
	}
	_, issues := Parse([]byte("version: 1\nvalidators: [{name: v, parties: [{hint: a, amulets: [1]}]}]\n"))
	assertIssues(t, issues, "error 2:44: validators[0].parties[0].amulets: expected a number, got a list")
}

func TestParseKeepsAnExplicitEmptyListApartFromAnOmittedOne(t *testing.T) {
	f := parseOK(t, "version: 1\npackages:\n  - {dar: a.dar, uploadTo: []}\n  - {dar: b.dar}\n  - {dar: c.dar, uploadTo: ~}\n")
	if p := f.Packages.List; p[0].UploadTo == nil || p[1].UploadTo != nil || p[2].UploadTo != nil {
		t.Errorf("uploadTo = %#v %#v %#v", p[0].UploadTo, p[1].UploadTo, p[2].UploadTo)
	}
}

func TestParseReportsSyntaxErrorsAndEmptyFiles(t *testing.T) {
	f, issues := Parse([]byte("version: 1\nvalidators: [a, b\n"))
	if f != nil || len(issues) != 1 || issues[0].Code != CodeSyntax || issues[0].Line == 0 {
		t.Errorf("syntax: %v %v", f, issues)
	}
	for _, src := range []string{"", "# only a comment\n", "---\n"} {
		_, issues = Parse([]byte(src))
		assertIssues(t, issues, "error the file is empty")
	}
	_, issues = Parse([]byte("- a\n- b\n"))
	assertIssues(t, issues, "error 1:1: expected a map, got a list")
}

func TestParseReportsTheLineOfASyntaxError(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"version: 1\nvalidators: [{name: a}\n", "error 2:0: did not find expected ',' or ']'"},
		{"version: 1\nauth: {mode: a\nbasePort: 1\n", "error 2:0: did not find expected ',' or '}'"},
		{"version: 1\nvalidators:\n  - name: a\n  name: b\n", "error 3:0: did not find expected '-' indicator"},
		{"version: 1\nname: a\nsv:\n  synchronizers: []\n x: 1\n", "error 5:0: did not find expected key"},
		{"version: 1\nname: !a!b c\n", "error 2:0: found undefined tag handle"},
		{"version: 1\nname: *\n", "error 2:0: did not find expected alphabetic or numeric character"},
		{"version: 1\nname: a: b\n", "error 2:0: mapping values are not allowed in this context"},
	} {
		t.Run(tc.src, func(t *testing.T) {
			_, issues := Parse([]byte(tc.src))
			assertIssues(t, issues, tc.want)
		})
	}
}

func TestParseStopsExpandingAliasesAtTheLimit(t *testing.T) {
	list := func(anchor, first string) string {
		return "[&" + anchor + " " + first + strings.Repeat(", *"+anchor, 99) + "]"
	}
	rights := list("r", "CanActAs")
	parties := list("p", "{hint: h, rights: "+rights+"}")
	users := list("u", "{id: x, parties: "+parties+"}")
	src := "version: 1\nvalidators: " + list("v", "{name: a, users: "+users+"}") + "\n"
	_, issues := Parse([]byte(src))
	assertIssues(t, issues, "error 1:1: the file has more than 100000 values once YAML aliases are expanded")
}

func TestLoadReadsAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "localnet.yaml")
	if err := os.WriteFile(path, []byte("version: 1\nvalidators: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, issues, err := Load(path)
	if err != nil || len(issues) != 0 || f.Validators.Count != 2 {
		t.Errorf("Load = %+v, %v, %v", f, issues, err)
	}
	if _, _, err := Load(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("Load of a missing file returned no error")
	}
}

func TestIssueString(t *testing.T) {
	for _, tc := range []struct {
		issue Issue
		want  string
	}{
		{Issue{Line: 3, Column: 5, Path: "basePort", Message: "m"}, "3:5: basePort: m"},
		{Issue{Path: "basePort", Message: "m"}, "basePort: m"},
		{Issue{Message: "m"}, "m"},
	} {
		if got := tc.issue.String(); got != tc.want {
			t.Errorf("String() = %q, want %q", got, tc.want)
		}
	}
}
