package lifecycle

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/term"
)

type ErrorCode = string

const (
	ErrCodeComposeFail  ErrorCode = "COMPOSE_FAILED"
	ErrCodeInstanceBusy ErrorCode = "INSTANCE_BUSY"
	ErrCodeNotRunning   ErrorCode = "INSTANCE_NOT_RUNNING"
	ErrCodeNotFound     ErrorCode = "INSTANCE_NOT_FOUND"
	ErrCodeFetchFail    ErrorCode = "SPLICE_FETCH_FAILED"

	ErrCodePortsInUse         ErrorCode = "PORTS_IN_USE"
	ErrCodeCantonOOM          ErrorCode = "CANTON_OOM"
	ErrCodeContainerUnhealthy ErrorCode = "CONTAINER_UNHEALTHY"

	ErrCodeSynchronizerBootstrap ErrorCode = "SYNCHRONIZER_BOOTSTRAP_FAILED"

	ErrCodeRemoteConfig ErrorCode = "REMOTE_CONFIG_UNSUPPORTED"
	ErrCodeSaveConfig   ErrorCode = "CONFIG_SAVE_FAILED"
	ErrCodeProvision    ErrorCode = "PROVISION_FAILED"
	ErrCodeVerify       ErrorCode = "VERIFY_FAILED"

	ErrCodeRestorePending   ErrorCode = "RESTORE_PENDING"
	ErrCodeRecreateRequired ErrorCode = "RECREATE_REQUIRED"
)

type FriendlyError struct {
	Code         ErrorCode
	Summary      string
	Remediation  []string
	Cause        error
	IncludeCause bool
}

func (f *FriendlyError) Error() string {
	if f.Cause != nil && f.IncludeCause {
		return fmt.Sprintf("error · code %s · %s (%s)", f.Code, f.Summary, f.Cause.Error())
	}
	return fmt.Sprintf("error · code %s · %s", f.Code, f.Summary)
}

func (f *FriendlyError) Unwrap() error { return f.Cause }

func unreadableStateRefusal(name string) string {
	return fmt.Sprintf(
		"cannot read the registry entry for %q at %s, so it was left untouched. "+
			"If the file is damaged, move it aside (for example to state.json.broken) and run the command again",
		name, registry.PathFor(name))
}

func NewFriendly(code ErrorCode, summary string, cause error, remediation ...string) *FriendlyError {
	return &FriendlyError{
		Code:        code,
		Summary:     summary,
		Remediation: remediation,
		Cause:       cause,
	}
}

func AsFriendly(err error) *FriendlyError {
	var f *FriendlyError
	if errors.As(err, &f) {
		return f
	}
	return nil
}

func RenderFriendly(w io.Writer, f *FriendlyError) {
	if f == nil {
		return
	}
	var body strings.Builder
	body.WriteString(term.Errorc("error"))
	body.WriteString(term.Dimc(" · code "))
	body.WriteString(term.Textc(string(f.Code)))
	body.WriteString(term.Dimc(" · "))
	body.WriteString(term.Faintc(fmt.Sprintf("devkit.dev/e/%s", f.Code)))
	body.WriteString("\n")
	body.WriteString(term.Textc(f.Summary))
	if len(f.Remediation) > 0 {
		body.WriteString("\n\n")
		body.WriteString(term.Dimc("Try one of:"))
		body.WriteString("\n")
		for i, r := range f.Remediation {
			body.WriteString("  ")
			body.WriteString(term.Brandc(fmt.Sprintf("%d.", i+1)))
			body.WriteString(" ")
			body.WriteString(term.Textc(r))
			if i < len(f.Remediation)-1 {
				body.WriteString("\n")
			}
		}
	}
	_, _ = fmt.Fprintln(w, term.Box(term.BoxError, body.String()))
}

func FriendlyExit(errw io.Writer, err error, fallback int) int {
	if err == nil {
		return 0
	}
	code := fallback
	var ece exitcode.ExitCodeError
	if errors.As(err, &ece) {
		code = int(ece)
	}
	f := AsFriendly(err)
	if f != nil && term.IsTerminal(errw) {
		RenderFriendly(errw, f)
		return code
	}
	_, _ = fmt.Fprintln(errw, err.Error())
	return code
}
