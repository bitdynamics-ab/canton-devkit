package check

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func failingReport() types.CheckReport {
	return types.CheckReport{
		Target:  types.CheckTarget{Kind: "local", Name: "lab"},
		Overall: types.CheckUnhealthy,
		Summary: types.CheckSummary{Failed: 1},
		Results: []types.CheckResult{{ID: "host.docker", Suite: "host", Status: types.CheckFail, Message: "Docker is not running"}},
	}
}

func TestWriteReportAppendsTheJobSummary(t *testing.T) {
	summary := filepath.Join(t.TempDir(), "summary.md")
	if err := os.WriteFile(summary, []byte("earlier step\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_STEP_SUMMARY", summary)
	var out bytes.Buffer
	if err := WriteReport(&out, FormatGitHub, "", failingReport(), Output{Title: "canton-devkit check"}); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(body), "earlier step\n### canton-devkit check · lab") || !strings.Contains(string(body), "| fail | <code>host.docker</code> |") {
		t.Fatalf("job summary:\n%s", body)
	}
	if !strings.Contains(out.String(), "::error title=host.docker::Docker is not running") || strings.Contains(out.String(), "| Result |") {
		t.Fatalf("stdout:\n%s", out.String())
	}
}

func TestWriteReportLeavesTheJobSummaryAloneForOtherFormats(t *testing.T) {
	summary := filepath.Join(t.TempDir(), "summary.md")
	t.Setenv("GITHUB_STEP_SUMMARY", summary)
	if err := WriteReport(&bytes.Buffer{}, FormatTable, "", failingReport(), Output{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(summary); !os.IsNotExist(err) {
		t.Fatalf("the table format wrote a job summary: %v", err)
	}
}

func TestWriteReportWritesTheJUnitFile(t *testing.T) {
	t.Setenv("GITHUB_STEP_SUMMARY", "")
	path := filepath.Join(t.TempDir(), "check.xml")
	var out bytes.Buffer
	if err := WriteReport(&out, FormatJSON, path, failingReport(), Output{Title: "canton-devkit check"}); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `<testsuites name="canton-devkit check" tests="1" failures="1"`) {
		t.Fatalf("junit file:\n%s", body)
	}
	if !strings.HasPrefix(out.String(), "{") {
		t.Fatalf("stdout is not the JSON report:\n%s", out.String())
	}

	err = WriteReport(&out, FormatJSON, filepath.Join(t.TempDir(), "missing", "check.xml"), failingReport(), Output{})
	if err == nil || !strings.Contains(err.Error(), "write --junit-file") {
		t.Fatalf("err = %v, want the --junit-file write to fail", err)
	}
}
