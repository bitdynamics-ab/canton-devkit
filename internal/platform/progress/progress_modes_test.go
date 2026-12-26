package progress

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func TestValidateProgressMode(t *testing.T) {
	for _, mode := range []string{"text", "json", "github"} {
		if err := ValidateProgressMode(mode); err != nil {
			t.Errorf("%s: %v", mode, err)
		}
	}
	err := ValidateProgressMode("ndjson")
	if err == nil || !strings.Contains(err.Error(), `--progress must be one of text,json,github (got "ndjson")`) {
		t.Errorf("err = %v", err)
	}
}

func TestNewProgress_SelectsRendererByMode(t *testing.T) {
	var out, errw bytes.Buffer
	text := NewTextProgress(&out, &errw)
	if got := NewProgress(ProgressModeText, opBuild, "x", text); got != Progress(text) {
		t.Errorf("text mode must keep the caller's renderer, got %T", got)
	}

	NewProgress(ProgressModeJSON, opBuild, "x", text).StartStep(stepQuiet, "")
	var ev types.ProgressEvent
	if err := json.Unmarshal(out.Bytes(), &ev); err != nil || ev.Operation != opBuild || ev.Step != stepQuiet.Name {
		t.Errorf("json mode wrote %q (%v)", out.String(), err)
	}

	out.Reset()
	NewProgress(ProgressModeGitHub, opBuild, "x", text).StartStep(stepQuiet, "")
	if out.String() != "::group::Working quietly\n" {
		t.Errorf("github mode wrote %q", out.String())
	}
}

func TestGitHubProgress_GroupsStepsAndAnnotates(t *testing.T) {
	var out bytes.Buffer
	g := NewGitHubProgress(&out, &out)
	g.Mask("eyJ.secret.sig")
	g.StartStep(stepShown, "canton-demo")
	_, _ = g.Out().Write([]byte("Container demo-canton Stopped\n"))
	g.FinishStep(stepShown, "")
	g.Warn("100% disk: slow\nretrying")
	g.StartStep(stepDump, "postgres")
	g.FailStep(stepDump, "Dumping data failed", errors.New("exit 1, see log: pg_dumpall"))
	g.Done("")

	want := "::add-mask::eyJ.secret.sig\n" +
		"::group::Working in the open (canton-demo)\n" +
		"Container demo-canton Stopped\n" +
		"::endgroup::\n" +
		"::warning::100%25 disk: slow%0Aretrying\n" +
		"::group::Dumping data (postgres)\n" +
		"::endgroup::\n" +
		"::error title=Dumping data::Dumping data failed: exit 1, see log: pg_dumpall\n"
	if out.String() != want {
		t.Errorf("output mismatch\n--- got ---\n%s\n--- want ---\n%s", out.String(), want)
	}
}

func TestGitHubProgress_EscapesAnnotationProperties(t *testing.T) {
	var out bytes.Buffer
	g := NewGitHubProgress(&out, &out)
	g.FailStep(Step{Name: "odd", Label: "a:b,c"}, "boom", nil)
	if got := out.String(); got != "::error title=a%3Ab%2Cc::boom\n" {
		t.Errorf("got %q", got)
	}
}

func TestGitHubProgress_StartClosesAnOpenGroup(t *testing.T) {
	var out bytes.Buffer
	g := NewGitHubProgress(&out, &out)
	g.StartStep(stepShown, "")
	g.StartStep(stepQuiet, "")
	g.Done("Snapshot saved")
	want := "::group::Working in the open\n::endgroup::\n::group::Working quietly\n::endgroup::\nSnapshot saved\n"
	if out.String() != want {
		t.Errorf("got\n%s", out.String())
	}
}
