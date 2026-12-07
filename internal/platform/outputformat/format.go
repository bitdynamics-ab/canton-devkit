package outputformat

import (
	"fmt"
	"strings"
)

func ValidateFormat(got string, allowed ...string) error {
	for _, a := range allowed {
		if got == a {
			return nil
		}
	}
	return fmt.Errorf("--format must be one of %s (got %q)",
		strings.Join(allowed, ","), got)
}
