package lifecycle

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/preflight"
)

func osPipe() (*os.File, *os.File, error) { return os.Pipe() }
func readAll(t *testing.T, r io.Reader) string {
	t.Helper()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return string(b)
}

func TestFriendlyError_ErrorIsMachineReadable(t *testing.T) {
	withCause := NewFriendly(ErrCodePortsInUse, "two ports busy",
		errors.New("bind: address in use"),
		"kill 88341", "use --ports …")
	withCause.IncludeCause = true
	got := withCause.Error()
	for _, want := range []string{"code PORTS_IN_USE", "two ports busy", "address in use"} {
		if !strings.Contains(got, want) {
			t.Errorf("Error() missing %q: %q", want, got)
		}
	}
	if strings.Contains(got, "\x1b[") {
		t.Errorf("Error() should not contain ANSI escapes: %q", got)
	}

	noCause := NewFriendly(preflight.ErrCodeDockerDown, "docker daemon unreachable", nil)
	if strings.Contains(noCause.Error(), "()") {
		t.Errorf("Error() with no cause should not emit empty parens: %q", noCause.Error())
	}
}

func TestFriendlyError_DoesNotLeakCauseByDefault(t *testing.T) {
	cause := errors.New("bind /var/run/secret.sock: address in use on 127.0.0.1:8080")
	f := NewFriendly(ErrCodePortsInUse, "two ports busy", cause, "kill them")
	got := f.Error()
	if !strings.Contains(got, "two ports busy") {
		t.Errorf("Error() missing summary: %q", got)
	}
	for _, leak := range []string{"/var/run/secret.sock", "127.0.0.1:8080", "address in use"} {
		if strings.Contains(got, leak) {
			t.Errorf("Error() leaked cause detail %q: %q", leak, got)
		}
	}
	if !errors.Is(f, cause) {
		t.Error("cause should still be reachable via errors.Is even when not in Error()")
	}
	f.IncludeCause = true
	if !strings.Contains(f.Error(), "address in use") {
		t.Errorf("IncludeCause=true should append cause, got: %q", f.Error())
	}
}

func TestFriendlyExit_BoxRendersOnTTYWithoutColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	err := NewFriendly(preflight.ErrCodeDockerDown, "docker daemon unreachable", nil, "start docker")

	var buf bytes.Buffer
	_ = FriendlyExit(&buf, err, 99)
	if strings.Contains(buf.String(), "┃") {
		t.Errorf("non-TTY writer should not render box, got: %q", buf.String())
	}

	r, w, err2 := osPipe()
	if err2 != nil {
		t.Skipf("os.Pipe unavailable: %v", err2)
	}
	defer func() { _ = r.Close() }()
	_ = FriendlyExit(w, err, 99)
	if err := w.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	out := readAll(t, r)
	if strings.Contains(out, "┃") {
		t.Errorf("os.Pipe (not a TTY) should not render box, got: %q", out)
	}
	if !strings.Contains(out, "code DOCKER_DOWN") {
		t.Errorf("pipe output missing one-line form: %q", out)
	}
}

func TestFriendlyError_UnwrapWalksCause(t *testing.T) {
	sentinel := errors.New("sentinel")
	wrapped := fmt.Errorf("layered: %w", sentinel)
	friendly := NewFriendly(ErrCodeFetchFail, "fetch failed", wrapped)

	if !errors.Is(friendly, sentinel) {
		t.Error("errors.Is should reach the original sentinel through FriendlyError")
	}
}

func TestAsFriendly_FindsThroughWrapping(t *testing.T) {
	inner := NewFriendly(ErrCodeInstanceBusy, "instance busy", nil, "wait")
	outer := fmt.Errorf("RunDown: %w", inner)
	got := AsFriendly(outer)
	if got == nil {
		t.Fatal("AsFriendly should find the FriendlyError through %w wrap")
	}
	if got.Code != ErrCodeInstanceBusy {
		t.Errorf("Code = %q, want %q", got.Code, ErrCodeInstanceBusy)
	}
}

func TestAsFriendly_NonFriendlyReturnsNil(t *testing.T) {
	if got := AsFriendly(errors.New("plain")); got != nil {
		t.Errorf("AsFriendly(plain) = %+v, want nil", got)
	}
	if got := AsFriendly(nil); got != nil {
		t.Errorf("AsFriendly(nil) = %+v, want nil", got)
	}
}

func TestRenderFriendly_ContainsCodeSummaryAndRemediation(t *testing.T) {
	err := NewFriendly(ErrCodePortsInUse,
		"Two ports DevKit needs are already bound by other processes.",
		nil,
		"Stop the conflicting processes  ·  kill 88341 88450",
		"Pick different ports  ·  dpm localnet up --ports wallet=4585",
		"Inspect host readiness  ·  dpm localnet doctor")
	var buf bytes.Buffer
	RenderFriendly(&buf, err)

	for _, want := range []string{
		"PORTS_IN_USE",
		"devkit.dev/e/PORTS_IN_USE",
		"already bound",
		"Try one of:",
		"1.", "2.", "3.",
		"kill 88341 88450",
		"dpm localnet doctor",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("Render output missing %q\nfull:\n%s", want, buf.String())
		}
	}
}

func TestRenderFriendly_NilIsNoOp(t *testing.T) {
	var buf bytes.Buffer
	RenderFriendly(&buf, nil)
	if buf.Len() != 0 {
		t.Errorf("nil should not write anything, got %q", buf.String())
	}
}

func TestFriendlyExit_NonTTYFallsBackToMachineReadable(t *testing.T) {
	err := NewFriendly(preflight.ErrCodeDockerDown, "docker daemon unreachable", nil, "start docker")
	var buf bytes.Buffer
	code := FriendlyExit(&buf, err, 99)
	if code != 99 {
		t.Errorf("FriendlyExit returned %d, want 99 (fallback when no ExitCodeError)", code)
	}
	if strings.Contains(buf.String(), "┃") {
		t.Errorf("non-TTY output should not include box-drawing chars, got %q", buf.String())
	}
	if !strings.Contains(buf.String(), "code DOCKER_DOWN") {
		t.Errorf("non-TTY output missing machine code, got %q", buf.String())
	}
}

func TestFriendlyExit_NilErrorReturnsZero(t *testing.T) {
	var buf bytes.Buffer
	if code := FriendlyExit(&buf, nil, 99); code != 0 {
		t.Errorf("nil err should return 0, got %d", code)
	}
	if buf.Len() != 0 {
		t.Errorf("nil err should not write, got %q", buf.String())
	}
}

func TestFriendlyExit_PreservesExitCodeError(t *testing.T) {
	var buf bytes.Buffer
	if code := FriendlyExit(&buf, exitcode.ExitCodeError(exitcode.ExitPreflightFail), 99); code != exitcode.ExitPreflightFail {
		t.Errorf("bare ExitCodeError: got %d, want ExitPreflightFail (%d)", code, exitcode.ExitPreflightFail)
	}

	wrapped := fmt.Errorf("wrap: %w", exitcode.ExitCodeError(exitcode.ExitTimeout))
	friendly := NewFriendly(ErrCodeInstanceBusy, "instance busy", wrapped, "wait")
	buf.Reset()
	if code := FriendlyExit(&buf, friendly, 99); code != exitcode.ExitTimeout {
		t.Errorf("wrapped ExitCodeError: got %d, want ExitTimeout (%d)", code, exitcode.ExitTimeout)
	}

	plain := fmt.Errorf("middleware: %w", exitcode.ExitCodeError(exitcode.ExitRuntimeFailure))
	buf.Reset()
	if code := FriendlyExit(&buf, plain, 99); code != exitcode.ExitRuntimeFailure {
		t.Errorf("plain-wrapped ExitCodeError: got %d, want ExitRuntimeFailure (%d)", code, exitcode.ExitRuntimeFailure)
	}
}

func TestUpFailureCodes_MatchWebUIRemediationKeys(t *testing.T) {
	for got, want := range map[ErrorCode]string{
		ErrCodePortsInUse:         "PORTS_IN_USE",
		ErrCodeCantonOOM:          "CANTON_OOM",
		ErrCodeContainerUnhealthy: "CONTAINER_UNHEALTHY",
	} {
		if got != want {
			t.Errorf("error code = %q, want %q", got, want)
		}
	}
}
