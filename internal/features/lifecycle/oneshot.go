package lifecycle

import (
	"context"
	"fmt"
	"slices"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const stateCompleted = "completed"

var knownOneShotServices = []string{"console", "multi-sync-ready", "multi-sync-startup"}

func oneShotServicesFor(s *registry.State) []string {
	return mergeServiceNames(knownOneShotServices, s.OneShotServices)
}

func oneShotSet(s *registry.State) map[string]bool {
	set := map[string]bool{}
	for _, name := range oneShotServicesFor(s) {
		set[name] = true
	}
	return set
}

type oneShotDetector interface {
	DetectOneShotServices(ctx context.Context) ([]string, error)
}

func detectOneShotServices(ctx context.Context, d oneShotDetector, s *registry.State, prog progress.Progress) []string {
	detected, err := d.DetectOneShotServices(ctx)
	if err != nil {
		prog.Warn(fmt.Sprintf("could not read one-shot services from docker compose config; using the known list: %v", err))
		return oneShotServicesFor(s)
	}
	return mergeServiceNames(oneShotServicesFor(s), detected)
}

func mergeServiceNames(lists ...[]string) []string {
	var out []string
	for _, l := range lists {
		for _, name := range l {
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	slices.Sort(out)
	return out
}
