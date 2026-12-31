package token

import (
	"context"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type Deps struct {
	LiveState     func(context.Context, string) (*registry.State, error)
	PutParty      func(instance string, create func(*registry.State) (registry.PartyRef, error)) (registry.PartyRef, error)
	DeleteParty   func(instance, alias string) (bool, error)
	SeedRoleParty func(instance string, ref registry.PartyRef) error
	PutToken      func(instance string, create func(*registry.State) (registry.TokenRef, error)) (registry.TokenRef, error)
}
