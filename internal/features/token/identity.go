package token

import (
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const DefaultRole = registry.DefaultParticipant

func Identities(instance string) []string {
	if instance != "" {
		if state, err := registry.Read(instance); err == nil {
			return participants.Names(state)
		}
	}
	return registry.BuiltinParticipantNames()
}
