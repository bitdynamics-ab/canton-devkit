package token

import (
	"errors"
	"net/http"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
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
	if errors.Is(err, registry.ErrNotFound) {
		return roleOrDefault(instance, role), nil
	}
	if err != nil {
		return "", err
	}
	p, err := participants.Resolve(state, role)
	return p.Name, err
}

func requireRole(w http.ResponseWriter, instance, role string) (string, bool) {
	state, err := registry.Read(instance)
	if errors.Is(err, registry.ErrNotFound) {
		return roleOrDefault(instance, role), true
	}
	if err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
		return "", false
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
