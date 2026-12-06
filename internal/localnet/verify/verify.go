package verify

import (
	"context"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/localnet/provision"
	"github.com/bitdynamics-ab/canton-devkit/internal/topology"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
)

const Prefix = "declared."

var balanceSlack = big.NewRat(1, 1_000_000)

type Options struct {
	Instance       string
	StrictBalances bool
	StrictVetting  bool
	Now            func() time.Time
	OpenDAR        func(path string) (provision.DAR, error)
	Needs          []string
}

type Provider struct {
	plan    *types.TopologyPlan
	clients provision.Clients
	opts    Options
	aliases map[string]string
	nodes   map[string]*observed
	dars    map[string]darSet
	vetted  map[string]vetRows
	wallets map[string]walletSet
}

type observed struct {
	ledger    provision.Ledger
	id        string
	namespace string
	syncs     map[string]string
	err       error
}

type darSet struct {
	dars []provision.DAR
	err  error
}

type vetRows struct {
	bySync map[string]map[string]bool
	err    error
}

type walletSet struct {
	users []string
	err   error
}

func New(plan *types.TopologyPlan, clients provision.Clients, o Options) *Provider {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.OpenDAR == nil {
		o.OpenDAR = provision.OpenDAR
	}
	p := &Provider{
		plan:    plan,
		clients: clients,
		opts:    o,
		aliases: map[string]string{},
		nodes:   map[string]*observed{},
		dars:    map[string]darSet{},
		vetted:  map[string]vetRows{},
		wallets: map[string]walletSet{},
	}
	for _, s := range plan.Synchronizers {
		p.aliases[s.Name] = s.Alias
	}
	return p
}

func (p *Provider) Checks(context.Context) ([]check.Check, error) {
	var out []check.Check
	add := func(id, name string, run func(ctx context.Context) check.Outcome) {
		out = append(out, check.Check{ID: Prefix + id, Suite: "declared", Name: name, Needs: p.opts.Needs, Run: run})
	}
	for _, n := range p.plan.Nodes {
		if n.Kind != topology.NodeKindValidator {
			continue
		}
		add("validator."+n.Name, n.Name+" validator", func(ctx context.Context) check.Outcome { return p.validator(ctx, n.Name) })
		for _, c := range n.Synchronizers {
			add("connection."+n.Name+"."+c.Synchronizer, n.Name+" on "+c.Synchronizer, func(ctx context.Context) check.Outcome { return p.connection(ctx, n.Name, c.Synchronizer) })
		}
	}
	for _, party := range provision.Parties(p.plan) {
		add("party."+party.Node+"."+party.Hint, party.Hint+" on "+party.Node, func(ctx context.Context) check.Outcome { return p.party(ctx, party) })
	}
	for _, u := range p.plan.Users {
		add("user."+u.Node+"."+u.ID, u.ID+" on "+u.Node, func(ctx context.Context) check.Outcome { return p.user(ctx, u) })
	}
	for _, w := range provision.Wallets(p.plan) {
		add("wallet."+w.Node+"."+w.User, w.User+" wallet on "+w.Node, func(ctx context.Context) check.Outcome { return p.wallet(ctx, w) })
	}
	for _, f := range provision.FundedParties(p.plan) {
		add("balance."+f.Node+"."+f.Hint, f.Hint+" balance on "+f.Node, func(ctx context.Context) check.Outcome { return p.balance(ctx, f) })
	}
	for _, pkg := range p.plan.Packages {
		for _, node := range pkg.UploadTo {
			add("package."+pkg.Name+"."+node, pkg.Name+" on "+node, func(ctx context.Context) check.Outcome { return p.uploaded(ctx, pkg, node) })
		}
	}
	for _, cell := range p.plan.Vetting {
		add("vetting."+cell.Package+"."+cell.Node+"."+cell.Synchronizer, cell.Package+" vetted by "+cell.Node+" on "+cell.Synchronizer,
			func(ctx context.Context) check.Outcome { return p.vetting(ctx, cell) })
	}
	for _, pkg := range p.plan.Packages {
		for _, node := range pkg.UploadTo {
			for _, sync := range p.undeclaredSyncs(pkg.Name, node) {
				add("vetting."+pkg.Name+"."+node+"."+sync, pkg.Name+" vetted by "+node+" on "+sync,
					func(ctx context.Context) check.Outcome { return p.undeclaredVetting(ctx, pkg.Name, node, sync) })
			}
		}
	}
	return out, nil
}

func (p *Provider) planNode(name string) *types.TopologyNode {
	i := slices.IndexFunc(p.plan.Nodes, func(n types.TopologyNode) bool { return n.Name == name })
	if i < 0 {
		return nil
	}
	return &p.plan.Nodes[i]
}

func (p *Provider) syncNames(node string) []string {
	n := p.planNode(node)
	if n == nil {
		return nil
	}
	out := make([]string, 0, len(n.Synchronizers))
	for _, c := range n.Synchronizers {
		out = append(out, c.Synchronizer)
	}
	return out
}

func (p *Provider) undeclaredSyncs(pkg, node string) []string {
	var out []string
	for _, sync := range p.syncNames(node) {
		declared := slices.ContainsFunc(p.plan.Vetting, func(c types.TopologyVetCell) bool {
			return c.Package == pkg && c.Node == node && c.Synchronizer == sync
		})
		if !declared {
			out = append(out, sync)
		}
	}
	return out
}

func (p *Provider) node(ctx context.Context, name string) (*observed, error) {
	if n, ok := p.nodes[name]; ok {
		return n, n.err
	}
	n := &observed{syncs: map[string]string{}}
	p.nodes[name] = n
	n.err = func() error {
		l, err := p.clients.Ledger(ctx, name)
		if err != nil {
			return err
		}
		n.ledger = l
		id, err := l.GetParticipantId(ctx)
		if err != nil {
			return fmt.Errorf("read the participant id: %w", err)
		}
		n.id = id.GetParticipantId()
		n.namespace = strings.TrimPrefix(n.id, "participant::")
		connected, err := l.ConnectedSynchronizersAll(ctx)
		if err != nil {
			return fmt.Errorf("list the connected synchronizers: %w", err)
		}
		for _, s := range connected {
			n.syncs[s.Alias] = s.ID
		}
		return nil
	}()
	return n, n.err
}

func unreachable(node string, err error) check.Outcome {
	return check.Fail("cannot reach %s", node).WithDetail(err.Error())
}

func (p *Provider) validator(ctx context.Context, node string) check.Outcome {
	v, err := p.clients.Validator(node)
	if err != nil {
		return check.Fail("no validator API for %s", node).WithDetail(err.Error())
	}
	if err := v.Ready(ctx); err != nil {
		return check.Fail("the validator app is not ready").WithDetail(err.Error())
	}
	n, err := p.node(ctx, node)
	if err != nil {
		return unreachable(node, err)
	}
	return check.Pass("ready, participant %s", n.id).WithEvidence("participant_id", n.id)
}

func (p *Provider) connection(ctx context.Context, node, sync string) check.Outcome {
	n, err := p.node(ctx, node)
	if err != nil {
		return unreachable(node, err)
	}
	alias := p.aliases[sync]
	if id := n.syncs[alias]; id != "" {
		return check.Pass("connected to %s", alias).WithEvidence("synchronizer_id", id)
	}
	return check.Fail("not connected to %s", alias).WithDetail("connected: " + strings.Join(sortedKeys(n.syncs), ", "))
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func (p *Provider) party(ctx context.Context, ref provision.PartyRef) check.Outcome {
	n, err := p.node(ctx, ref.Node)
	if err != nil {
		return unreachable(ref.Node, err)
	}
	id := ref.Hint + "::" + n.namespace
	details, err := n.ledger.GetParties(ctx, []string{id})
	if err != nil {
		return check.Fail("cannot look up %s", ref.Hint).WithDetail(err.Error())
	}
	local := false
	for _, d := range details {
		if d.GetParty() == id && d.GetIsLocal() {
			local = true
		}
	}
	if !local {
		return check.Fail("%s is not hosted on %s", ref.Hint, ref.Node).WithEvidence("party", id)
	}
	hosted, err := n.ledger.ConnectedSynchronizersFor(ctx, id)
	if err != nil {
		return check.Fail("cannot list the synchronizers of %s", ref.Hint).WithDetail(err.Error())
	}
	var on, missing []string
	for _, sync := range p.syncNames(ref.Node) {
		alias := p.aliases[sync]
		if slices.ContainsFunc(hosted, func(s ledger.ConnectedSynchronizer) bool { return s.ID != "" && s.ID == n.syncs[alias] }) {
			on = append(on, alias)
		} else {
			missing = append(missing, alias)
		}
	}
	if len(missing) > 0 {
		return check.Fail("%s is not on %s", ref.Hint, strings.Join(missing, ", ")).WithEvidence("party", id)
	}
	return check.Pass("%s on %s", id, strings.Join(on, ", ")).WithEvidence("party", id)
}

func (p *Provider) user(ctx context.Context, u types.TopologyUserPlan) check.Outcome {
	n, err := p.node(ctx, u.Node)
	if err != nil {
		return unreachable(u.Node, err)
	}
	got, err := n.ledger.GetUser(ctx, u.ID)
	if err != nil {
		return check.Fail("user %s not found", u.ID).WithDetail(err.Error())
	}
	partyID := func(hint string) string { return hint + "::" + n.namespace }
	want, err := provision.DeclaredRights(u, partyID)
	if err != nil {
		return check.Fail("the declared rights are invalid").WithDetail(err.Error())
	}
	have, err := n.ledger.UserRights(ctx, u.ID)
	if err != nil {
		return check.Fail("cannot read the rights of %s", u.ID).WithDetail(err.Error())
	}
	var missing []string
	for _, r := range want {
		if !slices.Contains(have, r) {
			missing = append(missing, r)
		}
	}
	if len(missing) > 0 {
		return check.Fail("%d declared %s missing", len(missing), plural(len(missing), "right is", "rights are")).WithDetail(strings.Join(missing, "\n"))
	}
	if u.PrimaryParty != "" && got.GetPrimaryParty() != partyID(u.PrimaryParty) {
		return check.Warn("primary party is %s, want %s; provisioning keeps an existing user's primary party", orNone(got.GetPrimaryParty()), partyID(u.PrimaryParty))
	}
	return check.Pass("%d %s", len(want), plural(len(want), "right", "rights"))
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func (p *Provider) walletUsers(ctx context.Context, node string) ([]string, error) {
	if w, ok := p.wallets[node]; ok {
		return w.users, w.err
	}
	var users []string
	v, err := p.clients.Validator(node)
	if err == nil {
		users, err = v.WalletUsers(ctx)
	}
	p.wallets[node] = walletSet{users: users, err: err}
	return users, err
}

func (p *Provider) wallet(ctx context.Context, w provision.WalletRef) check.Outcome {
	users, err := p.walletUsers(ctx, w.Node)
	if err != nil {
		return check.Fail("cannot list the wallet users of %s", w.Node).WithDetail(err.Error())
	}
	if !slices.Contains(users, w.User) {
		return check.Fail("%s has no wallet on %s", w.User, w.Node)
	}
	return check.Pass("onboarded for %s", w.Party)
}

func (p *Provider) balance(ctx context.Context, f types.TopologyPartyPlan) check.Outcome {
	want, ok := new(big.Rat).SetString(f.Amulets)
	if !ok {
		return check.Fail("amulets %q is not a decimal", f.Amulets)
	}
	user, _ := provision.WalletUser(p.plan, f.Node, f.Hint)
	w, err := p.clients.Wallet(f.Node, user)
	if err != nil {
		return check.Fail("no wallet API for %s", user).WithDetail(err.Error())
	}
	raw, err := w.Balance(ctx)
	if err != nil {
		return check.Fail("cannot read the balance of %s", user).WithDetail(err.Error())
	}
	have, ok := new(big.Rat).SetString(raw)
	if !ok {
		return check.Fail("balance %q is not a decimal", raw)
	}
	shown := strings.TrimRight(strings.TrimRight(have.FloatString(10), "0"), ".")
	if new(big.Rat).Sub(want, have).Cmp(balanceSlack) > 0 {
		out := check.Warn("holds %s, declared at least %s", shown, f.Amulets)
		if p.opts.StrictBalances {
			out.Status = types.CheckFail
		}
		return out.WithEvidence("balance", shown)
	}
	return check.Pass("holds %s, at least %s", shown, f.Amulets).WithEvidence("balance", shown)
}

func (p *Provider) packageDARs(name string) ([]provision.DAR, error) {
	if d, ok := p.dars[name]; ok {
		return d.dars, d.err
	}
	i := slices.IndexFunc(p.plan.Packages, func(pkg types.TopologyPackagePlan) bool { return pkg.Name == name })
	var set darSet
	if i < 0 {
		set.err = fmt.Errorf("the plan has no package %q", name)
	} else {
		set.dars, set.err = p.openDARs(p.plan.Packages[i])
	}
	p.dars[name] = set
	return set.dars, set.err
}

func (p *Provider) openDARs(pkg types.TopologyPackagePlan) ([]provision.DAR, error) {
	paths := []string{pkg.Path}
	if pkg.Source == topology.PackageSourceDaml {
		found, err := topology.DiscoverDARs(pkg.Path)
		if err != nil {
			return nil, err
		}
		paths = paths[:0]
		for _, d := range found {
			paths = append(paths, d.Path)
		}
	}
	out := make([]provision.DAR, 0, len(paths))
	for _, path := range paths {
		d, err := p.opts.OpenDAR(path)
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", path, err)
		}
		out = append(out, d)
	}
	return out, nil
}

func darFailure(err error) check.Outcome {
	return check.Fail("cannot read the package's DARs").WithDetail(err.Error()).
		WithRemediation("Build the project, or run up again to build and upload it.")
}

func (p *Provider) uploaded(ctx context.Context, pkg types.TopologyPackagePlan, node string) check.Outcome {
	dars, err := p.packageDARs(pkg.Name)
	if err != nil {
		return darFailure(err)
	}
	n, err := p.node(ctx, node)
	if err != nil {
		return unreachable(node, err)
	}
	var missing []string
	for _, d := range dars {
		st, err := n.ledger.GetPackageStatus(ctx, d.Main)
		if err != nil {
			return check.Fail("cannot look up %s", d.Name).WithDetail(err.Error())
		}
		if st.GetPackageStatus() != lapiv2.PackageStatus_PACKAGE_STATUS_REGISTERED {
			missing = append(missing, d.Name+" ("+short(d.Main)+")")
		}
	}
	if len(missing) > 0 {
		return check.Fail("not uploaded: %s", strings.Join(missing, ", "))
	}
	return check.Pass("%d %s uploaded", len(dars), plural(len(dars), "DAR", "DARs"))
}

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func (p *Provider) vettedOn(ctx context.Context, pkg, node string) (map[string]map[string]bool, *observed, []provision.DAR, error) {
	dars, err := p.packageDARs(pkg)
	if err != nil {
		return nil, nil, nil, err
	}
	n, err := p.node(ctx, node)
	if err != nil {
		return nil, nil, nil, err
	}
	key := pkg + "\x00" + node
	if v, ok := p.vetted[key]; ok {
		return v.bySync, n, dars, v.err
	}
	var ids []string
	for _, d := range dars {
		ids = append(ids, d.Packages...)
	}
	rows, err := n.ledger.ListVettedPackages(ctx, ledger.VettedPackagesFilter{PackageIDs: ids, ParticipantIDs: []string{n.id}})
	bySync := map[string]map[string]bool{}
	now := p.opts.Now()
	for _, row := range rows {
		if row.GetParticipantId() != n.id {
			continue
		}
		for _, v := range row.GetPackages() {
			if vettedAt(v, now) {
				if bySync[row.GetSynchronizerId()] == nil {
					bySync[row.GetSynchronizerId()] = map[string]bool{}
				}
				bySync[row.GetSynchronizerId()][v.GetPackageId()] = true
			}
		}
	}
	p.vetted[key] = vetRows{bySync: bySync, err: err}
	return bySync, n, dars, err
}

func vettedAt(v *lapiv2.VettedPackage, now time.Time) bool {
	if from := v.GetValidFromInclusive(); from != nil && now.Before(from.AsTime()) {
		return false
	}
	if until := v.GetValidUntilExclusive(); until != nil && !now.Before(until.AsTime()) {
		return false
	}
	return true
}

func (p *Provider) vetting(ctx context.Context, cell types.TopologyVetCell) check.Outcome {
	bySync, n, dars, err := p.vettedOn(ctx, cell.Package, cell.Node)
	if err != nil {
		return check.Fail("cannot list the vetted packages").WithDetail(err.Error())
	}
	alias := p.aliases[cell.Synchronizer]
	sync := n.syncs[alias]
	if sync == "" {
		return check.Fail("%s is not connected to %s", cell.Node, alias)
	}
	var missing, all int
	var fixes []string
	for _, d := range dars {
		gaps := 0
		for _, id := range d.Packages {
			all++
			if !bySync[sync][id] {
				gaps++
			}
		}
		if gaps > 0 {
			missing += gaps
			fixes = append(fixes, fmt.Sprintf("canton-devkit localnet dar vet %s --instance %s --participant %s --synchronizer %s", d.Main, p.opts.Instance, cell.Node, alias))
		}
	}
	if missing > 0 {
		return check.Fail("%d of %d packages are not vetted on %s", missing, all, alias).WithRemediation(fixes...)
	}
	return check.Pass("%d packages vetted on %s", all, alias)
}

func (p *Provider) undeclaredVetting(ctx context.Context, pkg, node, syncName string) check.Outcome {
	bySync, n, dars, err := p.vettedOn(ctx, pkg, node)
	if err != nil {
		return check.Fail("cannot list the vetted packages").WithDetail(err.Error())
	}
	alias := p.aliases[syncName]
	sync := n.syncs[alias]
	vetted := false
	for _, d := range dars {
		if bySync[sync][d.Main] {
			vetted = true
		}
	}
	if sync == "" || !vetted {
		return check.Pass("not vetted on %s, as declared", alias)
	}
	out := check.Warn("vetted on %s, which the topology does not declare", alias)
	if p.opts.StrictVetting {
		out.Status = types.CheckFail
	}
	return out
}
