package token

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

var ErrLiveCheckFailed = errors.New("cannot confirm that the LocalNet is running")

type endpointLookup func(role string) (string, error)

func (d Deps) endpoints(ctx context.Context, instance string) endpointLookup {
	live := sync.OnceValues(func() (*registry.State, error) { return d.LiveState(ctx, instance) })
	return func(role string) (string, error) {
		state, err := live()
		if errors.Is(err, registry.ErrNotFound) {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrLiveCheckFailed, err)
		}
		return ledgerEndpoint(state, role), nil
	}
}

func (l endpointLookup) find(role string) (string, error) {
	if l == nil {
		return "", nil
	}
	return l(role)
}
