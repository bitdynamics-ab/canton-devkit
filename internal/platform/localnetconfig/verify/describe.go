package verify

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func Describe(c types.LocalNetConfigCheck) string {
	return fmt.Sprintf("%s %s on %s: %s", c.Kind, c.Name, c.Validator, c.Message)
}

func Summary(r types.LocalNetConfigVerifyResponse) string {
	return fmt.Sprintf("%d passed, %d warnings, %d failed", r.Passed, r.Warnings, r.Failed)
}
