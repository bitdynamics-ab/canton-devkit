package localnet

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	v05 "github.com/bitdynamics-ab/canton-devkit/internal/platform/splice/v05"
	v06 "github.com/bitdynamics-ab/canton-devkit/internal/platform/splice/v06"
	v07 "github.com/bitdynamics-ab/canton-devkit/internal/platform/splice/v07"
	v08 "github.com/bitdynamics-ab/canton-devkit/internal/platform/splice/v08"
	v09 "github.com/bitdynamics-ab/canton-devkit/internal/platform/splice/v09"
	v10 "github.com/bitdynamics-ab/canton-devkit/internal/platform/splice/v10"
	v11 "github.com/bitdynamics-ab/canton-devkit/internal/platform/splice/v11"
	v12 "github.com/bitdynamics-ab/canton-devkit/internal/platform/splice/v12"
)

func adapterFor(v splice.Version) (splice.Adapter, error) {
	switch v.Major {
	case "0.5":
		return v05.New(), nil
	case "0.6":
		return v06.New(), nil
	case "0.7":
		return v07.New(), nil
	case "0.8":
		return v08.New(), nil
	case "0.9":
		return v09.New(), nil
	case "0.10":
		return v10.New(), nil
	case "0.11":
		return v11.New(), nil
	case "0.12":
		return v12.New(), nil
	default:
		return nil, fmt.Errorf("no adapter registered for Splice major %q (tag %s) — this is a canton-devkit bug",
			v.Major, v.Tag)
	}
}

// CoreServicesFor returns nil when spliceVersion is not resolvable; callers
// treat nil as "skip the core-services check".
func CoreServicesFor(spliceVersion string) []string {
	v, err := splice.ResolveForOperation(spliceVersion)
	if err != nil {
		return nil
	}
	a, err := adapterFor(v)
	if err != nil {
		return nil
	}
	return a.CoreServices()
}
