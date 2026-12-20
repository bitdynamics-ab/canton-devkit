package progress

import (
	"errors"
	"fmt"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/preflight"
)

func TestCodedError_RoundTrip(t *testing.T) {
	base := errors.New("docker daemon refused connection")

	wrapped := WithCode(base, preflight.ErrCodeDockerDown)
	if got := CodeOf(wrapped); got != preflight.ErrCodeDockerDown {
		t.Errorf("CodeOf(wrapped) = %q, want %q", got, preflight.ErrCodeDockerDown)
	}
	if !errors.Is(wrapped, base) {
		t.Error("errors.Is(wrapped, base) = false; want true (Unwrap broken?)")
	}
	if got := wrapped.Error(); got != base.Error() {
		t.Errorf("wrapped.Error() = %q, want %q (CodedError must surface the cause's text)",
			got, base.Error())
	}
}

func TestWithCode_NilCause(t *testing.T) {
	if got := WithCode(nil, preflight.ErrCodeDockerDown); got != nil {
		t.Errorf("WithCode(nil, code) = %v, want nil", got)
	}
}

func TestCodeOf_NoCode(t *testing.T) {
	if got := CodeOf(errors.New("plain")); got != "" {
		t.Errorf("CodeOf(plain error) = %q, want \"\"", got)
	}
	if got := CodeOf(nil); got != "" {
		t.Errorf("CodeOf(nil) = %q, want \"\"", got)
	}
}

func TestCodeOf_DeepWrap(t *testing.T) {
	base := errors.New("docker daemon refused connection")
	coded := WithCode(base, preflight.ErrCodeDockerDown)
	wrappedAgain := fmt.Errorf("during start: %w", coded)
	wrappedTwice := fmt.Errorf("during bring-up: %w", wrappedAgain)

	if got := CodeOf(wrappedTwice); got != preflight.ErrCodeDockerDown {
		t.Errorf("CodeOf(2x-wrapped) = %q, want %q (errors.As traversal broken?)",
			got, preflight.ErrCodeDockerDown)
	}
}
