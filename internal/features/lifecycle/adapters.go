package lifecycle

import (
	"fmt"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
	v09 "github.com/bitdynamics-ab/canton-devkit/internal/platform/splice/v09"
	v10 "github.com/bitdynamics-ab/canton-devkit/internal/platform/splice/v10"
	v11 "github.com/bitdynamics-ab/canton-devkit/internal/platform/splice/v11"
)

var adapters = []splice.Adapter{
	v09.New(),
	v10.New(),
	v11.New(),
}

func adapterFor(v splice.Version) (splice.Adapter, error) {
	for _, a := range adapters {
		if a.MajorVersion() == v.Major {
			return a, nil
		}
	}
	oldest, newest := adapters[0], adapters[len(adapters)-1]
	if splice.IsNewerLine(v.Major, newest.MajorVersion()) {
		return newest, nil
	}
	if splice.IsNewerLine(oldest.MajorVersion(), v.Major) {
		return oldest, nil
	}
	return nil, fmt.Errorf("DevKit cannot tell which Splice line %q belongs to (supported: Splice %s)", v.Tag, splice.SupportedLinesText())
}

func adapterForInstance(state *registry.State) splice.Adapter {
	if v, err := splice.ResolveForOperation(state.SpliceVersion); err == nil {
		if a, err := adapterFor(v); err == nil {
			return a
		}
	}
	return adapters[0]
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
