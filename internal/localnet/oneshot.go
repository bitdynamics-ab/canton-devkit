package localnet

import (
	"context"
	"fmt"
	"slices"

	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

const stateCompleted = "completed"

var knownOneShotServices = []string{"console", "multi-sync-ready", "multi-sync-startup"}

func OneShotServicesFor(s *registry.State) []string {
	return mergeServiceNames(knownOneShotServices, s.OneShotServices)
}

func oneShotSet(s *registry.State) map[string]bool {
	set := map[string]bool{}
	for _, name := range OneShotServicesFor(s) {
		set[name] = true
	}
	return set
}

type oneShotDetector interface {
	DetectOneShotServices(ctx context.Context) ([]string, error)
}

func detectOneShotServices(ctx context.Context, d oneShotDetector, s *registry.State, prog Progress) []string {
	detected, err := d.DetectOneShotServices(ctx)
	if err != nil {
		prog.Warn(fmt.Sprintf("could not read one-shot services from docker compose config; using the known list: %v", err))
		return OneShotServicesFor(s)
	}
	return mergeServiceNames(OneShotServicesFor(s), detected)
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
