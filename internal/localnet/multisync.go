package localnet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/containers"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
)

const (
	MultiSyncProfileName = registry.TopologyProfileMultiSync

	multiSyncStartupService = "multi-sync-startup"
	multiSyncReadyService   = "multi-sync-ready"
)

var bootstrapTimeout = 15 * time.Minute

func IsMultiSync(profiles []string) bool {
	return slices.Contains(profiles, MultiSyncProfileName)
}

func MultiSyncOneShots() []string {
	return []string{multiSyncStartupService, multiSyncReadyService}
}

type synchronizerBootstrapper interface {
	StartOneShot(ctx context.Context, service string) error
	WaitForOneShots(ctx context.Context, services ...string) error
}

func bootstrapSynchronizers(ctx context.Context, b synchronizerBootstrapper) error {
	ctx, cancel := context.WithTimeout(ctx, bootstrapTimeout)
	defer cancel()
	if err := b.StartOneShot(ctx, multiSyncReadyService); err != nil {
		return withBootstrapHint(err)
	}
	if err := b.WaitForOneShots(ctx, MultiSyncOneShots()...); err != nil {
		return withBootstrapHint(err)
	}
	return nil
}

var bootstrapHints = []struct {
	marker string
	hint   string
}{
	{"has already been initialized for synchronizer", "the app-synchronizer was initialised with a different protocol version or identity; remove the instance with `localnet remove` and run `localnet up` again"},
	{"not found: value", "the synchronizer bootstrap script did not compile; this is a DevKit bug, please report it with the log above"},
	{"The synchronizer cannot be bootstrapped", "the app-sequencer or app-mediator is in a state that blocks bootstrap; check the canton container logs"},
}

func bootstrapHint(log string) string {
	for _, h := range bootstrapHints {
		if strings.Contains(log, h.marker) {
			return h.hint
		}
	}
	return ""
}

func withBootstrapHint(err error) error {
	if hint := bootstrapHint(err.Error()); hint != "" {
		return fmt.Errorf("%w\nhint: %s", err, hint)
	}
	return err
}

func rerunBootstrap(ctx context.Context, errw io.Writer, b synchronizerBootstrapper, state *registry.State) int {
	if err := bootstrapSynchronizers(ctx, b); err != nil {
		_, _ = fmt.Fprintf(errw, "The app-synchronizer bootstrap failed: %s\n", err)
		state.Status = registry.StatusPartial
		_ = registry.Write(state)
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return ExitTimeout
		}
		return ExitRuntimeFailure
	}
	return ExitSuccess
}

func serviceNames(infos []containers.Info) []string {
	var out []string
	for _, c := range infos {
		if c.Service != "" && !slices.Contains(out, c.Service) {
			out = append(out, c.Service)
		}
	}
	slices.Sort(out)
	return out
}

func excludeServices(services, excluded []string) []string {
	var out []string
	for _, s := range services {
		if !slices.Contains(excluded, s) {
			out = append(out, s)
		}
	}
	return out
}
