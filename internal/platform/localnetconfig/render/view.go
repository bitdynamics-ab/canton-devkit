package render

import (
	"slices"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/envkey"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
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
	Ports           types.LocalNetConfigNodePorts
}

type syncView struct {
	Name      string
	Alias     string
	Sequencer string
	Mediator  string
	SeqDB     string
	MedDB     string
	Ports     types.LocalNetConfigSyncPorts
}

type linkView struct {
	Participant string
	Alias       string
	Sequencer   string
	Priority    int
}

type expectView struct {
	Participant string
	Aliases     []string
}

type view struct {
	Shape             Shape
	Instance          string
	Audience          string
	LedgerUser        string
	DBConnections     int
	Validators        []validatorView
	Generated         []syncView
	Dedicated         []syncView
	Links             []linkView
	FlagParticipants  []string
	Expected          []expectView
	ConsoleValidators []validatorView
	OnboardingSecrets []string
}

func roleOn(p *types.LocalNetConfigPlan, name string) bool {
	for _, r := range p.UpstreamRoles {
		if r.Name == name {
			return r.On
		}
	}
	return false
}

func newView(p *types.LocalNetConfigPlan, s Shape) view {
	v := view{Shape: s, Instance: p.Instance, Audience: Audience, LedgerUser: LedgerUser, DBConnections: dbConnections}
	for _, role := range []string{localnetconfig.AppProvider, localnetconfig.AppUser} {
		if roleOn(p, role) {
			v.OnboardingSecrets = append(v.OnboardingSecrets, envkey.Segment(role)+"_VALIDATOR_ONBOARDING_SECRET")
		}
	}
	for _, n := range p.Nodes {
		if n.Origin != localnetconfig.OriginGenerated {
			continue
		}
		val := validatorView{
			Name:            n.Name,
			Seg:             envkey.Segment(n.Name),
			ParticipantDB:   "participant-" + n.Name,
			ValidatorDB:     "validator-" + n.Name,
			PartyHintPrefix: strings.ReplaceAll(n.Name, "-", "_"),
			Ports:           n.Ports,
		}
		v.Validators = append(v.Validators, val)
		v.OnboardingSecrets = append(v.OnboardingSecrets, onboardingSecretEnv(val))
	}
	aliases := map[string]syncView{}
	for _, sync := range p.Synchronizers {
		if sync.Name == localnetconfig.GlobalSynchronizer {
			continue
		}
		sv := syncView{Name: sync.Name, Alias: sync.Alias, Sequencer: sync.Sequencer, Mediator: sync.Mediator}
		if sync.Origin == localnetconfig.OriginGenerated {
			sv.SeqDB, sv.MedDB = sync.Databases[0], sync.Databases[1]
			sv.Ports = *sync.Ports
			v.Generated = append(v.Generated, sv)
		}
		v.Dedicated = append(v.Dedicated, sv)
		aliases[sync.Name] = sv
	}
	generated := map[string]validatorView{}
	for _, val := range v.Validators {
		generated[val.Name] = val
	}
	for _, n := range p.Nodes {
		expect := expectView{Participant: n.Name, Aliases: []string{localnetconfig.GlobalSynchronizer}}
		for _, c := range n.Synchronizers {
			sync, ok := aliases[c.Synchronizer]
			if !ok {
				continue
			}
			v.Links = append(v.Links, linkView{Participant: n.Name, Alias: sync.Alias, Sequencer: sync.Sequencer, Priority: c.Priority})
			expect.Aliases = append(expect.Aliases, sync.Alias)
		}
		if len(expect.Aliases) == 1 {
			continue
		}
		v.FlagParticipants = append(v.FlagParticipants, n.Name)
		v.Expected = append(v.Expected, expect)
		if val, ok := generated[n.Name]; ok {
			v.ConsoleValidators = append(v.ConsoleValidators, val)
		}
	}
	return v
}

func onboardingSecretEnv(v validatorView) string { return "DEVKIT_" + v.Seg + "_ONBOARDING_SECRET" }

func partyHintEnv(v validatorView) string { return "DEVKIT_" + v.Seg + "_PARTY_HINT" }

func (v view) upstreamMultiSync() bool {
	if len(v.Generated) > 0 || len(v.Dedicated) != 1 || v.Dedicated[0].Name != localnetconfig.AppSynchronizer {
		return false
	}
	var members []string
	for _, l := range v.Links {
		if l.Priority != 0 {
			return false
		}
		members = append(members, l.Participant)
	}
	slices.Sort(members)
	return slices.Equal(members, []string{localnetconfig.AppProvider, localnetconfig.AppUser})
}
