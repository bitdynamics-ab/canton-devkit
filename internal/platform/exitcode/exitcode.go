package exitcode

import "fmt"

// Exit codes. Stable across releases — scripts can depend on them.
const (
	ExitSuccess        = 0
	ExitUserError      = 1
	ExitPreflightFail  = 2
	ExitTimeout        = 3
	ExitRuntimeFailure = 4
	ExitCheckFailed    = 5
)

type ExitCodeError int

func (e ExitCodeError) Error() string { return fmt.Sprintf("exit code %d", int(e)) }

func AsExitError(code int) error {
	if code == 0 {
		return nil
	}
	return ExitCodeError(code)
}
