package check

import (
	"bytes"
	"context"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func reportFixture() types.CheckReport {
	results := []types.CheckResult{
		{ID: "host.docker", Suite: "host", Name: "Docker", Status: types.CheckPass, DurationMS: 12, Message: "Docker 29 is running"},
		{ID: "containers.healthy", Suite: "containers", Name: "Containers", Status: types.CheckFail, DurationMS: 340, Message: "1 of 3 containers is not healthy",
			Detail: "canton: unhealthy\nsplice: starting", Remediation: []string{"canton-devkit localnet restart lab"}},
		{ID: "participant.alpha.ledger", Suite: "participant", Name: "Ledger API", Status: types.CheckSkip, Message: "needs containers.healthy"},
		{ID: "ui.wallet.alpha", Suite: "ui", Name: "Wallet", Status: types.CheckWarn, DurationMS: 2001, Message: "wallet | alpha <not reachable>",
			Remediation: []string{"canton-devkit localnet logs lab --service nginx"}},
		{ID: "declared.party.alpha.issuer", Status: types.CheckPass, DurationMS: 5, Message: "hosted on global, 100% ready"},
	}
	summary, overall := Summarize(results)
	return types.CheckReport{
		SchemaVersion: 1,
		Target:        types.CheckTarget{Kind: "local", Name: "lab"},
		DevKitVersion: "1.2.3",
		SpliceVersion: "0.10.4",
		Fingerprint:   "sha256:abc",
		StartedAt:     "2026-12-07T10:00:00Z",
		DurationMS:    2358,
		Overall:       overall,
		Summary:       summary,
		Results:       results,
	}
}

func assertGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	golden := filepath.Join("testdata", "golden", name)
	if os.Getenv("DEVKIT_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s drifted (regenerate with DEVKIT_UPDATE_GOLDEN=1)\n--- got ---\n%s\n--- want ---\n%s", golden, got, want)
	}
}

func TestWriteJUnit(t *testing.T) {
	for _, c := range []struct {
		golden string
		strict bool
	}{{"junit.xml", false}, {"junit-strict.xml", true}} {
		var b bytes.Buffer
		if err := Write(&b, FormatJUnit, reportFixture(), Output{Title: "canton-devkit check", Strict: c.strict}); err != nil {
			t.Fatal(err)
		}
		var parsed junitSuites
		if err := xml.Unmarshal(b.Bytes(), &parsed); err != nil {
			t.Fatalf("%s is not well-formed XML: %v", c.golden, err)
		}
		assertGolden(t, c.golden, b.Bytes())
	}
}

func TestWriteGitHub(t *testing.T) {
	for _, c := range []struct {
		golden string
		strict bool
	}{{"github.txt", false}, {"github-strict.txt", true}} {
		var out, summary bytes.Buffer
		if err := Write(&out, FormatGitHub, reportFixture(), Output{Title: "canton-devkit check", Strict: c.strict, Summary: &summary}); err != nil {
			t.Fatal(err)
		}
		text := strings.ReplaceAll(out.String(), resumeToken(t, out.String()), "RESUME")
		assertGolden(t, c.golden, []byte(text+"--- job summary ---\n"+summary.String()))
	}
}

func resumeToken(t *testing.T, out string) string {
	t.Helper()
	first, _, _ := strings.Cut(out, "\n")
	token, ok := strings.CutPrefix(first, "::stop-commands::")
	if !ok || len(token) < 20 {
		t.Fatalf("the output starts with %q", first)
	}
	return token
}

func TestWriteGitHub_NothingQuotedIsReadAsACommand(t *testing.T) {
	r, err := Run(context.Background(), types.CheckReport{Target: types.CheckTarget{Name: "lab"}}, []Check{{ID: "a.quoted", Run: fixed(
		Fail("::error::forged").WithDetail("x\r::add-mask::owned\n##[error]forged").WithRemediation("a\n::stop-commands::forged"))}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var first, second bytes.Buffer
	for _, b := range []*bytes.Buffer{&first, &second} {
		if err := Write(b, FormatGitHub, r, Output{}); err != nil {
			t.Fatal(err)
		}
	}
	token := resumeToken(t, first.String())
	if token == resumeToken(t, second.String()) {
		t.Error("the token that ends the pause is not new for each report")
	}
	table, commands, ok := strings.Cut(first.String(), "\n::"+token+"::\n")
	if !ok || !strings.Contains(table, "::add-mask::owned") {
		t.Fatalf("the table is not between the pause and its end:\n%s", first.String())
	}
	if want := "::error title=a.quoted::::error::forged%0Ax%0A::add-mask::owned%0A##[error]forged%0A→ a%0A::stop-commands::forged\n"; commands != want {
		t.Errorf("commands\n%s\nwant\n%s", commands, want)
	}
}

func TestWriteGitHub_AnIDFromAFileKeepsTheTableWhole(t *testing.T) {
	r := reportFixture()
	r.Results = []types.CheckResult{{ID: "declared.user.beta.a|b`c`<d>", Status: types.CheckPass, Message: "2 rights"}}
	var out, summary bytes.Buffer
	if err := Write(&out, FormatGitHub, r, Output{Summary: &summary}); err != nil {
		t.Fatal(err)
	}
	if want := "| pass | <code>declared.user.beta.a\\|b&#96;c&#96;&lt;d&gt;</code> | 2 rights |\n"; !strings.Contains(summary.String(), want) {
		t.Errorf("no row %s in\n%s", want, summary.String())
	}
}

func TestWriteGitHubWithoutASummaryFile(t *testing.T) {
	var out bytes.Buffer
	if err := Write(&out, FormatGitHub, reportFixture(), Output{Title: "canton-devkit check"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "| Result |") {
		t.Fatalf("the job summary went to stdout:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "::error title=containers.healthy::") {
		t.Fatalf("no annotation for the failure:\n%s", out.String())
	}
}
