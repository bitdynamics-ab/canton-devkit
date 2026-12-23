package provision

import (
	"slices"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
)

type WalletRef struct {
	Node     string
	User     string
	Party    string
	Implicit bool
}

func Wallets(plan *types.LocalNetConfigPlan) []WalletRef {
	var out []WalletRef
	for _, u := range walletUsers(plan) {
		out = append(out, WalletRef{Node: u.Node, User: u.ID, Party: u.PrimaryParty})
	}
	for _, p := range fundedParties(plan) {
		user, implicit := WalletUser(plan, p.Node, p.Hint)
		if implicit && !slices.ContainsFunc(out, func(w WalletRef) bool { return w.Node == p.Node && w.User == user }) {
			out = append(out, WalletRef{Node: p.Node, User: user, Party: p.Hint, Implicit: true})
		}
	}
	return out
}

func FundedParties(plan *types.LocalNetConfigPlan) []types.LocalNetConfigPartyPlan {
	return fundedParties(plan)
}

type PartyRef struct {
	Node string
	Hint string
}

func Parties(plan *types.LocalNetConfigPlan) []PartyRef {
	var out []PartyRef
	add := func(node, hint string) {
		if hint != "" && !slices.Contains(out, PartyRef{node, hint}) {
			out = append(out, PartyRef{node, hint})
		}
	}
	for _, p := range plan.Parties {
		add(p.Node, p.Hint)
	}
	for _, u := range plan.Users {
		add(u.Node, u.PrimaryParty)
		for _, p := range u.Parties {
			add(u.Node, p.Hint)
		}
	}
	return out
}

func DeclaredRights(u types.LocalNetConfigUserPlan, partyID func(hint string) string) ([]string, error) {
	ids := map[string]string{}
	for _, p := range u.Parties {
		ids[p.Hint] = partyID(p.Hint)
	}
	primary := ""
	if u.PrimaryParty != "" {
		primary = partyID(u.PrimaryParty)
	}
	rights, anyParty, err := userRights(u, primary, ids)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rights)+1)
	for _, r := range rights {
		out = append(out, RightString(r))
	}
	if anyParty {
		out = append(out, "CanActAsAnyParty")
	}
	slices.Sort(out)
	return out, nil
}

func RightString(r *adminv2.Right) string {
	switch k := r.GetKind().(type) {
	case *adminv2.Right_CanActAs_:
		return "CanActAs " + k.CanActAs.GetParty()
	case *adminv2.Right_CanReadAs_:
		return "CanReadAs " + k.CanReadAs.GetParty()
	case *adminv2.Right_CanExecuteAs_:
		return "CanExecuteAs " + k.CanExecuteAs.GetParty()
	case *adminv2.Right_ParticipantAdmin_:
		return "ParticipantAdmin"
	case *adminv2.Right_IdentityProviderAdmin_:
		return "IdentityProviderAdmin"
	case *adminv2.Right_CanReadAsAnyParty_:
		return "CanReadAsAnyParty"
	case *adminv2.Right_CanExecuteAsAnyParty_:
		return "CanExecuteAsAnyParty"
	}
	return r.String()
}
