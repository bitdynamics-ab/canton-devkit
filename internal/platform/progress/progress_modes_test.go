package progress

import (
	"bytes"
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

func TestNewProgress_SelectsRendererByModeAndOperation(t *testing.T) {
	var out, errw bytes.Buffer
	if _, ok := NewProgress(ProgressModeText, types.OperationUp, "x", &out, &errw).(*TextProgress); !ok {
		t.Error("text up must keep TextProgress")
	}
	if _, ok := NewProgress(ProgressModeText, types.OperationApply, "x", &out, &errw).(*TextProgress); !ok {
		t.Error("text apply must use TextProgress, which prints its warnings and failures")
	}
	if _, ok := NewProgress(ProgressModeText, types.OperationDown, "x", &out, &errw).(OperationTextProgress); !ok {
		t.Error("text down must use OperationTextProgress")
	}
	if _, ok := NewProgress(ProgressModeJSON, types.OperationSnapshot, "x", &out, &errw).(*EventProgress); !ok {
		t.Error("json must use EventProgress")
	}
	if _, ok := NewProgress(ProgressModeGitHub, types.OperationRestore, "x", &out, &errw).(*GitHubProgress); !ok {
		t.Error("github must use GitHubProgress")
	}
}

func TestGitHubProgress_GroupsStepsAndAnnotates(t *testing.T) {
	var out bytes.Buffer
	g := NewGitHubProgress(&out, &out)
	g.Mask("eyJ.secret.sig")
	g.StartStep(StepStopServices, "canton-demo")
	_, _ = g.Out().Write([]byte("Container demo-canton Stopped\n"))
	g.FinishStep(StepStopServices, "")
	g.Warn("100% disk: slow\nretrying")
	g.StartStep(StepDumpDatabase, "postgres")
	g.FailStep(StepDumpDatabase, "Dumping Postgres failed", errors.New("exit 1, see log: pg_dumpall"))
	g.Done("")

	want := "::add-mask::eyJ.secret.sig\n" +
		"::group::Stopping services (canton-demo)\n" +
		"Container demo-canton Stopped\n" +
		"::endgroup::\n" +
		"::warning::100%25 disk: slow%0Aretrying\n" +
		"::group::Dumping Postgres (postgres)\n" +
		"::endgroup::\n" +
		"::error title=Dumping Postgres::Dumping Postgres failed: exit 1, see log: pg_dumpall\n"
	if out.String() != want {
		t.Errorf("output mismatch\n--- got ---\n%s\n--- want ---\n%s", out.String(), want)
	}
}

func TestGitHubProgress_EscapesAnnotationProperties(t *testing.T) {
	var out bytes.Buffer
	g := NewGitHubProgress(&out, &out)
	g.FailStep(Step("a:b,c"), "boom", nil)
	if got := out.String(); got != "::error title=a%3Ab%2Cc::boom\n" {
		t.Errorf("got %q", got)
	}
}

func TestGitHubProgress_StartClosesAnOpenGroup(t *testing.T) {
	var out bytes.Buffer
	g := NewGitHubProgress(&out, &out)
	g.StartStep(StepAcquireLock, "")
	g.StartStep(StepQuiesce, "")
	g.Done("Snapshot saved")
	want := "::group::Acquiring instance lock\n::endgroup::\n::group::Pausing writers\n::endgroup::\nSnapshot saved\n"
	if out.String() != want {
		t.Errorf("got\n%s", out.String())
	}
}
