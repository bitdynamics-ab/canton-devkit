package lifecycle

import "errors"

type CodedError struct {
	Code  string
	Cause error
}

func (e *CodedError) Error() string {
	if e.Cause == nil {
		return e.Code
	}
	return e.Cause.Error()
}

func (e *CodedError) Unwrap() error { return e.Cause }

func WithCode(cause error, code string) error {
	if cause == nil {
		return nil
	}
	return &CodedError{Code: code, Cause: cause}
}

func CodeOf(err error) string {
	if err == nil {
		return ""
	}
	var ce *CodedError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

const (
	ErrCodePortsInUse = "PORTS_IN_USE"

	ErrCodeCantonOOM = "CANTON_OOM"

	ErrCodeContainerUnhealthy = "CONTAINER_UNHEALTHY"
)
