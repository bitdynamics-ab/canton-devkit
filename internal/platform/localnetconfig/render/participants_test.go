package render

import (
	"reflect"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestParticipantsFromThePlan(t *testing.T) {
	got := Participants(planFor(t, "0.10.2", "basePort: 6000\n"+goldenCases[2].src))
	byName := map[string]registry.Participant{}
	var names []string
	for _, p := range got {
		byName[p.Name] = p
		names = append(names, p.Name)
	}
	if !reflect.DeepEqual(names, []string{"sv", "app-provider", "app-user", "trader", "issuer"}) {
		t.Fatalf("names = %v", names)
	}
	trader := byName["trader"]
	want := registry.Participant{
		Name:          "trader",
		Kind:          registry.ParticipantKindValidator,
		InternalPorts: map[string]int{"ledger": 20101, "admin": 20102, "json": 20175, "validator_admin": 20103},
		HostPorts:     map[string]int{"ledger": 6101, "admin": 6102, "json": 6175, "validator_admin": 6103},
		Auth:          registry.ParticipantAuth{Mode: registry.AuthModeLocalNetHS256, User: LedgerUser, Audience: Audience},
		Synchronizers: []string{"global", "settlement", "app-synchronizer"},
	}
	if !reflect.DeepEqual(trader, want) {
		t.Errorf("trader = %+v\nwant %+v", trader, want)
	}
	provider := byName["app-provider"]
	if !provider.Builtin || provider.UIPortKey != "app_provider_ui" || provider.InternalPorts["ledger"] != 3901 ||
		provider.HostPorts["ledger"] == 0 || !reflect.DeepEqual(provider.Synchronizers, []string{"global", "app-synchronizer"}) {
		t.Errorf("app-provider = %+v", provider)
	}
	if sv := byName["sv"]; !reflect.DeepEqual(sv.Synchronizers, []string{"global"}) || sv.Kind != registry.ParticipantKindSV {
		t.Errorf("sv = %+v", sv)
	}
}

func TestParticipantsNameASynchronizerByItsAlias(t *testing.T) {
	src := "dedicatedSynchronizers: {settlement: {alias: private}}\nvalidators: [{name: trader, synchronizers: [{name: settlement}]}]\n"
	for _, p := range Participants(planFor(t, "0.10.2", src)) {
		want := []string{"global"}
		if p.Name == "trader" {
			want = append(want, "private")
		}
		if !reflect.DeepEqual(p.Synchronizers, want) {
			t.Errorf("%s synchronizers = %v, want %v", p.Name, p.Synchronizers, want)
		}
	}
}

func TestParticipantsWithoutABasePortPublishOnEphemeralPorts(t *testing.T) {
	for _, p := range Participants(planFor(t, "0.10.2", goldenCases[0].src)) {
		if p.HostPorts != nil {
			t.Errorf("%s host ports = %v", p.Name, p.HostPorts)
		}
	}
}
