package check

import (
	"context"
	"fmt"
)

type Provider interface {
	Checks(ctx context.Context) ([]Check, error)
}

type ProviderFunc func(ctx context.Context) ([]Check, error)

func (f ProviderFunc) Checks(ctx context.Context) ([]Check, error) { return f(ctx) }

func Collect(ctx context.Context, base []Check, providers ...Provider) ([]Check, error) {
	out := append([]Check(nil), base...)
	for _, p := range providers {
		more, err := p.Checks(ctx)
		if err != nil {
			return nil, err
		}
		out = append(out, more...)
	}
	seen := map[string]bool{}
	for _, c := range out {
		if seen[c.ID] {
			return nil, fmt.Errorf("two checks share the ID %s", c.ID)
		}
		seen[c.ID] = true
	}
	return out, nil
}
