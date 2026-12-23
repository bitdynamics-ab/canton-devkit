package provision

import (
	"slices"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

func expectPlan() *types.LocalNetConfigPlan {
	return &types.LocalNetConfigPlan{
		Parties: []types.LocalNetConfigPartyPlan{
			{Node: "alpha", Hint: "issuer", Amulets: "10"},
			{Node: "alpha", Hint: "treasury", Amulets: "5"},
			{Node: "beta", Hint: "bob"},
		},
		Users: []types.LocalNetConfigUserPlan{
			{Node: "alpha", ID: "issuer-app", PrimaryParty: "issuer", Rights: []string{"CanReadAs", "ParticipantAdmin", "CanActAsAnyParty"},
				Parties: []types.LocalNetConfigUserPartyPlan{{Hint: "auditor", Rights: []string{"CanReadAs"}}}},
			{Node: "beta", ID: "ops", Rights: []string{"ParticipantAdmin"}},
		},
	}
}

func TestWallets_UsersWithAPrimaryPartyAndFundedPartiesWithoutOne(t *testing.T) {
	got := Wallets(expectPlan())
	want := []WalletRef{
		{Node: "alpha", User: "issuer-app", Party: "issuer"},
		{Node: "alpha", User: "treasury", Party: "treasury", Implicit: true},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("wallets %+v, want %+v", got, want)
	}
	if f := FundedParties(expectPlan()); len(f) != 2 || f[1].Hint != "treasury" {
		t.Fatalf("funded %+v", f)
	}
}

func TestParties_IncludesPartiesNamedByUsers(t *testing.T) {
	got := Parties(expectPlan())
	want := []PartyRef{{"alpha", "issuer"}, {"alpha", "treasury"}, {"beta", "bob"}, {"alpha", "auditor"}}
	if !slices.Equal(got, want) {
		t.Fatalf("parties %+v, want %+v", got, want)
	}
}

func TestDeclaredRights_MatchesWhatProvisioningGrants(t *testing.T) {
	id := func(hint string) string { return hint + "::ns" }
	got, err := DeclaredRights(expectPlan().Users[0], id)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"CanActAs issuer::ns", "CanActAsAnyParty", "CanReadAs auditor::ns", "CanReadAs issuer::ns", "ParticipantAdmin"}
	if !slices.Equal(got, want) {
		t.Fatalf("rights %v, want %v", got, want)
	}
	if _, err := DeclaredRights(types.LocalNetConfigUserPlan{ID: "x", Rights: []string{"CanActAs"}}, id); err == nil {
		t.Fatal("CanActAs without a primary party must be rejected")
	}
}

func TestRightString(t *testing.T) {
	for want, r := range map[string]*adminv2.Right{
		"CanActAs p":            {Kind: &adminv2.Right_CanActAs_{CanActAs: &adminv2.Right_CanActAs{Party: "p"}}},
		"CanReadAs p":           {Kind: &adminv2.Right_CanReadAs_{CanReadAs: &adminv2.Right_CanReadAs{Party: "p"}}},
		"CanExecuteAs p":        {Kind: &adminv2.Right_CanExecuteAs_{CanExecuteAs: &adminv2.Right_CanExecuteAs{Party: "p"}}},
		"ParticipantAdmin":      {Kind: &adminv2.Right_ParticipantAdmin_{ParticipantAdmin: &adminv2.Right_ParticipantAdmin{}}},
		"IdentityProviderAdmin": {Kind: &adminv2.Right_IdentityProviderAdmin_{IdentityProviderAdmin: &adminv2.Right_IdentityProviderAdmin{}}},
		"CanReadAsAnyParty":     {Kind: &adminv2.Right_CanReadAsAnyParty_{CanReadAsAnyParty: &adminv2.Right_CanReadAsAnyParty{}}},
		"CanExecuteAsAnyParty":  {Kind: &adminv2.Right_CanExecuteAsAnyParty_{CanExecuteAsAnyParty: &adminv2.Right_CanExecuteAsAnyParty{}}},
	} {
		if got := RightString(r); got != want {
			t.Errorf("RightString = %q, want %q", got, want)
		}
	}
}
