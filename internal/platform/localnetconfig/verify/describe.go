package verify

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func Describe(c types.LocalNetConfigCheck) string {
	return fmt.Sprintf("%s %s on %s: %s", c.Kind, c.Name, c.Validator, c.Message)
}

func Summary(r types.LocalNetConfigVerifyResponse) string {
	return fmt.Sprintf("%d passed, %s, %d failed", r.Passed, count(r.Warnings, "warning"), r.Failed)
}
