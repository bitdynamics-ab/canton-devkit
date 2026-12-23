package token

import (
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const DefaultRole = registry.DefaultParticipant

func roleOrDefault(instance, role string) string {
	if role != "" {
		return role
	}
	if instance != "" {
		if state, err := registry.Read(instance); err == nil {
			return participants.Default(state)
		}
	}
	return DefaultRole
}

func resolveRole(instance, role string) (string, error) {
	state, err := registry.Read(instance)
	if err != nil {
		return roleOrDefault(instance, role), nil
	}
	p, err := participants.Resolve(state, role)
	return p.Name, err
}

func requireRole(w http.ResponseWriter, instance, role string) (string, bool) {
	state, err := registry.Read(instance)
	if err != nil {
		return roleOrDefault(instance, role), true
	}
	p, ok := participants.Require(w, state, role)
	return p.Name, ok
}

func Identities(instance string) []string {
	if instance != "" {
		if state, err := registry.Read(instance); err == nil {
			return participants.Names(state)
		}
	}
	return registry.BuiltinParticipantNames()
}
