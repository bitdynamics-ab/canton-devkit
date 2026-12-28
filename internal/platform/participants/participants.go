package participants

import (
	"fmt"
	"slices"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

type UnknownError struct {
	Name     string
	Instance string
	Known    []string
}

func (e *UnknownError) Error() string {
	return fmt.Sprintf("unknown validator %q on instance %q (validators: %s)",
		e.Name, e.Instance, strings.Join(e.Known, ", "))
}

func List(s *registry.State) []registry.Participant {
	if s.Topology == nil {
		return registry.BuiltinTopology(s.SpliceVersion, s.Profiles, s.Ports, s.Credentials).Participants
	}
	t := registry.Topology{Participants: slices.Clone(s.Topology.Participants)}
	t.SyncParticipants(s.Ports, s.Credentials)
	return t.Participants
}

func Names(s *registry.State) []string {
	return names(List(s))
}

func names(ps []registry.Participant) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.Name)
	}
	return out
}

func GatewayPortKey(p registry.Participant) string {
	if p.UIPortKey != "" {
		return p.UIPortKey
	}
	return "sv_ui"
}

func Default(s *registry.State) string {
	if s.Topology != nil && s.Topology.DefaultParticipant != "" {
		return s.Topology.DefaultParticipant
	}
	return registry.DefaultParticipant
}

func Resolve(s *registry.State, name string) (registry.Participant, error) {
	if name == "" {
		name = Default(s)
	}
	ps := List(s)
	for _, p := range ps {
		if p.Name == name {
			return p, nil
		}
	}
	return registry.Participant{}, &UnknownError{Name: name, Instance: s.Name, Known: names(ps)}
}

func Validate(s *registry.State, name string) error {
	_, err := Resolve(s, name)
	return err
}

func Credentials(s *registry.State) []registry.Credential {
	var out []registry.Credential
	for _, p := range List(s) {
		if p.Auth.JWT == "" {
			continue
		}
		out = append(out, registry.Credential{Role: p.Name, User: p.Auth.User, Audience: p.Auth.Audience, JWT: p.Auth.JWT})
	}
	return out
}

func CredentialInputs(s *registry.State, p registry.Participant) (splice.CredentialInputs, error) {
	if p.Builtin {
		inputs, err := splice.LoadCredentialInputs(s.ProjectDir, []string{p.Name})
		if err != nil {
			return splice.CredentialInputs{}, err
		}
		return inputs[0], nil
	}
	if p.Auth.User == "" || p.Auth.Audience == "" {
		return splice.CredentialInputs{}, fmt.Errorf("participant %q has no recorded ledger user and audience", p.Name)
	}
	return splice.CredentialInputs{Participant: p.Name, User: p.Auth.User, Audience: p.Auth.Audience}, nil
}

func Token(s *registry.State, p registry.Participant) (string, error) {
	if p.Auth.JWT != "" {
		return p.Auth.JWT, nil
	}
	in, err := CredentialInputs(s, p)
	if err != nil {
		return "", err
	}
	return splice.SignToken(in)
}
