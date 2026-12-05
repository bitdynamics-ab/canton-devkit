package render

import (
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
)

const (
	Audience      = "https://canton.network.global"
	LedgerUser    = "ledger-api-user"
	dbConnections = 8
)

type validatorView struct {
	Name            string
	Seg             string
	ParticipantDB   string
	ValidatorDB     string
	PartyHintPrefix string
	Ports           types.TopologyNodePorts
}

type syncView struct {
	Name      string
	Alias     string
	Sequencer string
	Mediator  string
	SeqDB     string
	MedDB     string
	Ports     types.TopologySyncPorts
}

type view struct {
	Shape             Shape
	Instance          string
	Audience          string
	LedgerUser        string
	DBConnections     int
	Validators        []validatorView
	Generated         []syncView
	OnboardingSecrets []string
}

func roleOn(p *types.TopologyPlan, name string) bool {
	for _, r := range p.UpstreamRoles {
		if r.Name == name {
			return r.On
		}
	}
	return false
}

func newView(p *types.TopologyPlan, s Shape) view {
	v := view{Shape: s, Instance: p.Instance, Audience: Audience, LedgerUser: LedgerUser, DBConnections: dbConnections}
	for _, role := range []string{topology.AppProvider, topology.AppUser} {
		if roleOn(p, role) {
			v.OnboardingSecrets = append(v.OnboardingSecrets, participants.EnvSegment(role)+"_VALIDATOR_ONBOARDING_SECRET")
		}
	}
	for _, n := range p.Nodes {
		if n.Origin != topology.OriginGenerated {
			continue
		}
		val := validatorView{
			Name:            n.Name,
			Seg:             participants.EnvSegment(n.Name),
			ParticipantDB:   "participant-" + n.Name,
			ValidatorDB:     "validator-" + n.Name,
			PartyHintPrefix: strings.ReplaceAll(n.Name, "-", "_"),
			Ports:           n.Ports,
		}
		v.Validators = append(v.Validators, val)
		v.OnboardingSecrets = append(v.OnboardingSecrets, onboardingSecretEnv(val))
	}
	for _, sync := range p.Synchronizers {
		if sync.Origin != topology.OriginGenerated {
			continue
		}
		v.Generated = append(v.Generated, syncView{
			Name: sync.Name, Alias: sync.Alias, Sequencer: sync.Sequencer, Mediator: sync.Mediator,
			SeqDB: sync.Databases[0], MedDB: sync.Databases[1], Ports: *sync.Ports,
		})
	}
	return v
}

func onboardingSecretEnv(v validatorView) string { return "DEVKIT_" + v.Seg + "_ONBOARDING_SECRET" }

func partyHintEnv(v validatorView) string { return "DEVKIT_" + v.Seg + "_PARTY_HINT" }
