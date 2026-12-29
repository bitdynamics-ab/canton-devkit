package lifecycle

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

var adapters = []splice.Adapter{
	v05.New(),
	v06.New(),
	v07.New(),
	v08.New(),
	v09.New(),
	v10.New(),
	v11.New(),
	v12.New(),
}

func adapterFor(v splice.Version) (splice.Adapter, error) {
	for _, a := range adapters {
		if a.MajorVersion() == v.Major {
			return a, nil
		}
	}
	newest := adapters[len(adapters)-1]
	if splice.IsNewerLine(v.Major, newest.MajorVersion()) {
		return newest, nil
	}
	return nil, fmt.Errorf("DevKit cannot run Splice %s (oldest supported line: %s)", v.Tag, adapters[0].MajorVersion())
}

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
