package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"
)

const (
	TopologyProfileDefault   = "default"
	TopologyProfileMultiSync = "multi-sync"
	TopologyProfileCustom    = "custom"

	ParticipantKindSV        = "sv"
	ParticipantKindValidator = "validator"

	AuthModeLocalNetHS256 = "localnet-hs256"

	SynchronizerKindGlobal    = "global"
	SynchronizerKindDedicated = "dedicated"
	GlobalSynchronizerAlias   = "global"
	AppSynchronizerAlias      = "app-synchronizer"

	HostBindingLoopback = "loopback"
	HostBindingAll      = "all"
	HostBindingIP       = "ip"
	HostKindLocal       = "local"

	DefaultParticipant = "app-provider"

	PortLedger         = "ledger"
	PortAdmin          = "admin"
	PortJSON           = "json"
	PortValidatorAdmin = "validator_admin"
)

type Topology struct {
	Profile            string         `json:"profile"`
	Participants       []Participant  `json:"participants"`
	Synchronizers      []Synchronizer `json:"synchronizers"`
	DefaultParticipant string         `json:"default_participant"`
	Fingerprint        string         `json:"fingerprint"`
	Source             string         `json:"source,omitempty"`
	Dirs               []string       `json:"dirs,omitempty"`
	DamlProject        string         `json:"daml_project,omitempty"`
	DamlProjectDefault bool           `json:"daml_project_default,omitempty"`
	Digest             string         `json:"digest,omitempty"`
	Applied            string         `json:"applied,omitempty"`
}

type Participant struct {
	Name          string          `json:"name"`
	Kind          string          `json:"kind"`
	Builtin       bool            `json:"builtin,omitempty"`
	ParticipantID string          `json:"participant_id,omitempty"`
	InternalPorts map[string]int  `json:"internal_ports"`
	Ports         map[string]int  `json:"ports"`
	HostPorts     map[string]int  `json:"host_ports,omitempty"`
	UIPortKey     string          `json:"ui_port_key,omitempty"`
	HasWalletUI   bool            `json:"has_wallet_ui,omitempty"`
	HasANS        bool            `json:"has_ans,omitempty"`
	Auth          ParticipantAuth `json:"auth"`
	Synchronizers []string        `json:"synchronizers,omitempty"`
}

type ParticipantAuth struct {
	Mode     string `json:"mode"`
	User     string `json:"user"`
	Audience string `json:"audience"`
	JWT      string `json:"jwt,omitempty"`
}

type Synchronizer struct {
	Alias string `json:"alias"`
	ID    string `json:"id,omitempty"`
	Kind  string `json:"kind"`
}

type HostBinding struct {
	Mode string `json:"mode"`
	IP   string `json:"ip,omitempty"`
}

type Host struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref,omitempty"`
}

type GeneratedFile struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	Generator string `json:"generator"`
}

type StepTiming struct {
	Step string `json:"step"`
	Ms   int64  `json:"ms"`
}

type builtinParticipant struct {
	name      string
	kind      string
	prefix    int
	uiPortKey string
	ans       bool
	appSync   bool
}

var builtinParticipants = []builtinParticipant{
	{name: "app-provider", kind: ParticipantKindValidator, prefix: 3, uiPortKey: "app_provider_ui", ans: true, appSync: true},
	{name: "app-user", kind: ParticipantKindValidator, prefix: 2, uiPortKey: "app_user_ui", ans: true, appSync: true},
	{name: "sv", kind: ParticipantKindSV, prefix: 4, uiPortKey: "sv_ui"},
}

var sidecarProfiles = []string{"observability", "prometheus", "grafana"}

func SidecarProfiles() []string { return slices.Clone(sidecarProfiles) }

var participantPortKeys = map[string]string{
	PortLedger:         "participant_ledger_",
	PortAdmin:          "participant_admin_",
	PortJSON:           "participant_json_",
	PortValidatorAdmin: "validator_admin_",
}

func PublishedParticipantAPIs() []string { return []string{PortLedger, PortAdmin, PortJSON} }

func ParticipantPortKey(api, name string) string { return participantPortKeys[api] + name }

func BuiltinParticipantNames() []string {
	names := make([]string, 0, len(builtinParticipants))
	for _, b := range builtinParticipants {
		names = append(names, b.name)
	}
	return names
}

func BuiltinTopology(spliceVersion string, profiles []string, ports map[string]int, creds map[string]Credential) *Topology {
	t := &Topology{
		Profile:            TopologyProfileDefault,
		DefaultParticipant: DefaultParticipant,
		Synchronizers:      []Synchronizer{{Alias: GlobalSynchronizerAlias, Kind: SynchronizerKindGlobal}},
	}
	multiSync := slices.Contains(profiles, TopologyProfileMultiSync)
	if multiSync {
		t.Profile = TopologyProfileMultiSync
		t.Synchronizers = append(t.Synchronizers, Synchronizer{Alias: AppSynchronizerAlias, Kind: SynchronizerKindDedicated})
	}
	for _, b := range builtinParticipants {
		synchronizers := []string{GlobalSynchronizerAlias}
		if multiSync && b.appSync {
			synchronizers = append(synchronizers, AppSynchronizerAlias)
		}
		t.Participants = append(t.Participants, Participant{
			Name:          b.name,
			Kind:          b.kind,
			Builtin:       true,
			InternalPorts: builtinInternalPorts(b.prefix),
			UIPortKey:     b.uiPortKey,
			Synchronizers: synchronizers,
		})
	}
	t.SyncParticipants(ports, creds)
	t.Fingerprint = TopologyFingerprint(spliceVersion, profiles, t)
	return t
}

func builtinInternalPorts(prefix int) map[string]int {
	return map[string]int{
		PortLedger:         prefix*1000 + 901,
		PortAdmin:          prefix*1000 + 902,
		PortJSON:           prefix*1000 + 975,
		PortValidatorAdmin: prefix*1000 + 903,
	}
}

func BuiltinInternalPorts(name string) map[string]int {
	for _, b := range builtinParticipants {
		if b.name == name {
			return builtinInternalPorts(b.prefix)
		}
	}
	return nil
}

func (t *Topology) SyncParticipants(ports map[string]int, creds map[string]Credential) {
	for i := range t.Participants {
		p := &t.Participants[i]
		captured := map[string]int{}
		for key, prefix := range participantPortKeys {
			if port, ok := ports[prefix+p.Name]; ok {
				captured[key] = port
			}
		}
		c, signed := creds[p.Name]
		if !p.Builtin {
			if len(captured) > 0 {
				p.Ports = captured
			}
			if signed {
				p.Auth.JWT = c.JWT
			}
			continue
		}
		p.Ports = captured
		p.Auth = ParticipantAuth{Mode: AuthModeLocalNetHS256, User: c.User, Audience: c.Audience, JWT: c.JWT}
		for _, b := range builtinParticipants {
			if b.name == p.Name {
				p.HasWalletUI = true
				p.HasANS = b.ans
			}
		}
	}
}

func (t *Topology) ParticipantNames() []string {
	names := make([]string, 0, len(t.Participants))
	for _, p := range t.Participants {
		names = append(names, p.Name)
	}
	return names
}

func TopologyFingerprint(spliceVersion string, profiles []string, t *Topology) string {
	type participant struct {
		Name          string         `json:"name"`
		Kind          string         `json:"kind"`
		InternalPorts map[string]int `json:"internal_ports"`
		Synchronizers []string       `json:"synchronizers"`
	}
	type synchronizer struct {
		Alias string `json:"alias"`
		Kind  string `json:"kind"`
	}
	input := struct {
		Splice        string         `json:"splice"`
		Profiles      []string       `json:"profiles"`
		Participants  []participant  `json:"participants"`
		Synchronizers []synchronizer `json:"synchronizers"`
		Init          string         `json:"init"`
	}{Splice: spliceVersion, Profiles: topologyProfiles(profiles)}
	for _, p := range t.Participants {
		syncs := slices.Clone(p.Synchronizers)
		sort.Strings(syncs)
		input.Participants = append(input.Participants, participant{Name: p.Name, Kind: p.Kind, InternalPorts: p.InternalPorts, Synchronizers: syncs})
	}
	sort.Slice(input.Participants, func(i, j int) bool { return input.Participants[i].Name < input.Participants[j].Name })
	for _, s := range t.Synchronizers {
		input.Synchronizers = append(input.Synchronizers, synchronizer{Alias: s.Alias, Kind: s.Kind})
	}
	sort.Slice(input.Synchronizers, func(i, j int) bool { return input.Synchronizers[i].Alias < input.Synchronizers[j].Alias })
	data, _ := json.Marshal(input)
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func topologyProfiles(profiles []string) []string {
	out := make([]string, 0, len(profiles))
	for _, p := range profiles {
		if slices.Contains(sidecarProfiles, p) || slices.Contains(out, p) {
			continue
		}
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
