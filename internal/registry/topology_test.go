package registry

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var baseProfiles = []string{"sv", "app-provider", "app-user", "swagger-ui"}

func TestBuiltinTopology_DefaultProfile(t *testing.T) {
	ports := map[string]int{"participant_ledger_app-user": 61123, "participant_admin_app-user": 61124}
	creds := map[string]Credential{"app-user": {User: "ledger-api-user", Audience: "aud", JWT: "eyJ.au.sig"}}
	top := BuiltinTopology("0.10.2", baseProfiles, ports, creds)

	if top.Profile != TopologyProfileDefault || top.DefaultParticipant != "app-provider" {
		t.Errorf("profile/default = %q/%q", top.Profile, top.DefaultParticipant)
	}
	if !reflect.DeepEqual(top.Synchronizers, []Synchronizer{{Alias: "global", Kind: SynchronizerKindGlobal}}) {
		t.Errorf("synchronizers = %+v", top.Synchronizers)
	}
	wantInternal := map[string]map[string]int{
		"app-provider": {"ledger": 3901, "admin": 3902, "json": 3975, "validator_admin": 3903},
		"app-user":     {"ledger": 2901, "admin": 2902, "json": 2975, "validator_admin": 2903},
		"sv":           {"ledger": 4901, "admin": 4902, "json": 4975, "validator_admin": 4903},
	}
	for _, p := range top.Participants {
		if !reflect.DeepEqual(p.InternalPorts, wantInternal[p.Name]) {
			t.Errorf("%s internal ports = %v", p.Name, p.InternalPorts)
		}
		if !p.Builtin || p.Auth.Mode != AuthModeLocalNetHS256 {
			t.Errorf("%s builtin/auth = %v/%+v", p.Name, p.Builtin, p.Auth)
		}
	}
	au := top.Participants[1]
	if !reflect.DeepEqual(au.Ports, map[string]int{"ledger": 61123, "admin": 61124}) || au.Auth.JWT != "eyJ.au.sig" {
		t.Errorf("app-user = %+v", au)
	}
	if top.Participants[2].Kind != ParticipantKindSV || top.Participants[0].Kind != ParticipantKindValidator {
		t.Error("sv must be kind sv and the app roles kind validator")
	}
	if !strings.HasPrefix(top.Fingerprint, "sha256:") || len(top.Fingerprint) != len("sha256:")+64 {
		t.Errorf("fingerprint = %q", top.Fingerprint)
	}
}

func TestBuiltinTopology_MultiSyncProfileAddsAppSynchronizer(t *testing.T) {
	top := BuiltinTopology("0.10.2", append(baseProfiles, "multi-sync"), nil, nil)
	if top.Profile != TopologyProfileMultiSync {
		t.Errorf("profile = %q", top.Profile)
	}
	want := []Synchronizer{
		{Alias: "global", Kind: SynchronizerKindGlobal},
		{Alias: "app-synchronizer", Kind: SynchronizerKindDedicated},
	}
	if !reflect.DeepEqual(top.Synchronizers, want) {
		t.Errorf("synchronizers = %+v", top.Synchronizers)
	}
	connected := map[string][]string{}
	for _, p := range top.Participants {
		connected[p.Name] = p.Synchronizers
	}
	wantConnected := map[string][]string{
		"app-provider": {"global", "app-synchronizer"},
		"app-user":     {"global", "app-synchronizer"},
		"sv":           {"global"},
	}
	if !reflect.DeepEqual(connected, wantConnected) {
		t.Errorf("participant synchronizers = %v", connected)
	}
	if top.Fingerprint == BuiltinTopology("0.10.2", baseProfiles, nil, nil).Fingerprint {
		t.Error("the multi-sync profile must change the fingerprint")
	}
}

func TestTopologyFingerprint_IgnoresRuntimeValuesAndSidecars(t *testing.T) {
	base := BuiltinTopology("0.10.2", baseProfiles, nil, nil).Fingerprint
	withRuntime := BuiltinTopology("0.10.2", baseProfiles,
		map[string]int{"participant_ledger_sv": 1234},
		map[string]Credential{"sv": {JWT: "eyJ.x.sig"}}).Fingerprint
	reordered := BuiltinTopology("0.10.2", []string{"swagger-ui", "app-user", "sv", "app-provider", "sv"}, nil, nil).Fingerprint
	withSidecars := BuiltinTopology("0.10.2", append(baseProfiles, "prometheus", "grafana", "observability"), nil, nil).Fingerprint
	for name, fp := range map[string]string{"runtime": withRuntime, "reordered": reordered, "sidecars": withSidecars} {
		if fp != base {
			t.Errorf("%s changed the fingerprint", name)
		}
	}
	if BuiltinTopology("0.10.3", baseProfiles, nil, nil).Fingerprint == base {
		t.Error("a different Splice version must change the fingerprint")
	}
	if BuiltinTopology("0.10.2", append(baseProfiles, "tokens-v2"), nil, nil).Fingerprint == base {
		t.Error("a protocol-changing profile must change the fingerprint")
	}
}

func TestSyncParticipants_TakesGeneratedPortsFromTheCapturedMap(t *testing.T) {
	top := BuiltinTopology("0.10.2", baseProfiles, nil, nil)
	top.Participants = append(top.Participants, Participant{
		Name:  "provider",
		Kind:  ParticipantKindValidator,
		Ports: map[string]int{"ledger": 5901},
		Auth:  ParticipantAuth{Mode: AuthModeLocalNetHS256, User: "ledger-api-user", Audience: "aud"},
	})
	top.SyncParticipants(map[string]int{"participant_ledger_provider": 9999, "participant_json_provider": 9975},
		map[string]Credential{"provider": {User: "other", Audience: "other", JWT: "jwt"}})
	gen := top.Participants[3]
	if !maps.Equal(gen.Ports, map[string]int{"ledger": 9999, "json": 9975}) {
		t.Errorf("generated ports = %v", gen.Ports)
	}
	if gen.Auth != (ParticipantAuth{Mode: AuthModeLocalNetHS256, User: "ledger-api-user", Audience: "aud", JWT: "jwt"}) {
		t.Errorf("generated auth = %+v", gen.Auth)
	}
	if gen.HasWalletUI || gen.Builtin {
		t.Errorf("generated participant gained built-in flags: %+v", gen)
	}
	top.SyncParticipants(nil, nil)
	if gen := top.Participants[3]; gen.Ports["ledger"] != 9999 || gen.Auth.JWT != "jwt" {
		t.Errorf("a sync with nothing captured dropped the recorded values: %+v", gen)
	}
}

func TestParticipantPortKeys(t *testing.T) {
	if got := ParticipantPortKey(PortAdmin, "alpha"); got != "participant_admin_alpha" {
		t.Errorf("ParticipantPortKey(admin, alpha) = %q", got)
	}
	if got := PublishedParticipantAPIs(); !slices.Equal(got, []string{PortLedger, PortAdmin, PortJSON}) {
		t.Errorf("PublishedParticipantAPIs = %v", got)
	}
	if got := BuiltinParticipantNames(); !slices.Equal(got, []string{"app-provider", "app-user", "sv"}) {
		t.Errorf("BuiltinParticipantNames = %v", got)
	}
}

func TestBuiltinTopology_UIFlags(t *testing.T) {
	want := map[string][2]bool{"app-provider": {true, true}, "app-user": {true, true}, "sv": {true, false}}
	for _, p := range BuiltinTopology("0.10.4", nil, nil, nil).Participants {
		if got := [2]bool{p.HasWalletUI, p.HasANS}; got != want[p.Name] {
			t.Errorf("%s wallet/ans = %v, want %v", p.Name, got, want[p.Name])
		}
	}
}

func TestSyncParticipants_RestoresUIFlagsOnEarlierRecords(t *testing.T) {
	topo := BuiltinTopology("0.10.4", nil, nil, nil)
	for i := range topo.Participants {
		topo.Participants[i].HasWalletUI = false
		topo.Participants[i].HasANS = false
	}
	topo.Participants = append(topo.Participants, Participant{Name: "alpha"})
	topo.SyncParticipants(nil, nil)
	for _, p := range topo.Participants {
		switch p.Name {
		case "alpha":
			if p.HasWalletUI || p.HasANS {
				t.Errorf("generated participant gained UI flags: %+v", p)
			}
		case "sv":
			if !p.HasWalletUI || p.HasANS {
				t.Errorf("sv flags = %v/%v", p.HasWalletUI, p.HasANS)
			}
		default:
			if !p.HasWalletUI || !p.HasANS {
				t.Errorf("%s flags = %v/%v", p.Name, p.HasWalletUI, p.HasANS)
			}
		}
	}
}

func TestBuiltinInternalPorts(t *testing.T) {
	for name, ledger := range map[string]int{"sv": 4901, "app-provider": 3901, "app-user": 2901} {
		ports := BuiltinInternalPorts(name)
		if ports[PortLedger] != ledger || ports[PortAdmin] != ledger+1 || ports[PortJSON] != ledger+74 || ports[PortValidatorAdmin] != ledger+2 {
			t.Errorf("%s: %v", name, ports)
		}
	}
	if BuiltinInternalPorts("trader") != nil {
		t.Error("a generated validator has built-in ports")
	}
}
