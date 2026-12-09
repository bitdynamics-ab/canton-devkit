package token

import "github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"

type Deps struct {
	PutParty      func(instance string, ref registry.PartyRef) (bool, error)
	DeleteParty   func(instance, alias string) (bool, error)
	SeedRoleParty func(instance string, ref registry.PartyRef) error
	PutToken      func(instance string, ref registry.TokenRef) (bool, error)
}
