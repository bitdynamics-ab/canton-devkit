package verify

import (
	"context"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/ledger"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/check"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/provision"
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
	Provisioned    map[string][]localnetconfig.ProvisionedDAR
	Needs          []string
	Wait           provision.RetryPolicy
	Settle         provision.RetryPolicy
}

type Provider struct {
	plan        *types.LocalNetConfigPlan
	clients     provision.Clients
	opts        Options
	waitUntil   time.Time
	settleUntil time.Time
	aliases     map[string]string
	nodes       map[string]*observed
	dars        map[string]darSet
	vetted      map[string]vetRows
	wallets     map[string]walletSet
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
	gone string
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

func New(plan *types.LocalNetConfigPlan, clients provision.Clients, o Options) *Provider {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.OpenDAR == nil {
		o.OpenDAR = provision.OpenDAR
	}
	p := &Provider{
		plan:      plan,
		clients:   clients,
		opts:      o,
		waitUntil: time.Now().Add(o.Wait.Budget),
		aliases:   map[string]string{},
		nodes:     map[string]*observed{},
		dars:      map[string]darSet{},
		vetted:    map[string]vetRows{},
		wallets:   map[string]walletSet{},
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
		if n.Kind != localnetconfig.NodeKindValidator {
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

func (p *Provider) planNode(name string) *types.LocalNetConfigNode {
	i := slices.IndexFunc(p.plan.Nodes, func(n types.LocalNetConfigNode) bool { return n.Name == name })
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
		declared := slices.ContainsFunc(p.plan.Vetting, func(c types.LocalNetConfigVetCell) bool {
			return c.Package == pkg && c.Node == node && c.Synchronizer == sync
		})
		if !declared {
			out = append(out, sync)
		}
	}
	return out
}

func (p *Provider) wait(ctx context.Context, op func(context.Context) error) error {
	return retryUntil(ctx, p.opts.Wait, p.waitUntil, op)
}

func (p *Provider) settle(ctx context.Context, op func(context.Context) error) error {
	if p.settleUntil.IsZero() {
		p.settleUntil = time.Now().Add(p.opts.Settle.Budget)
	}
	return retryUntil(ctx, p.opts.Settle, p.settleUntil, op)
}

func retryUntil(ctx context.Context, policy provision.RetryPolicy, deadline time.Time, op func(context.Context) error) error {
	policy.Budget = time.Until(deadline).Round(time.Millisecond)
	if policy.Budget <= 0 {
		return op(ctx)
	}
	return policy.Do(ctx, op)
}

func (p *Provider) node(ctx context.Context, name string) (*observed, error) {
	if n, ok := p.nodes[name]; ok {
		return n, n.err
	}
	n := &observed{syncs: map[string]string{}}
	p.nodes[name] = n
	n.ledger, n.err = p.clients.Ledger(ctx, name)
	if n.err != nil {
		return n, n.err
	}
	seen := false
	n.err = p.wait(ctx, func(ctx context.Context) error {
		if err := n.read(ctx); err != nil {
			return err
		}
		seen = true
		for _, sync := range p.syncNames(name) {
			if alias := p.aliases[sync]; n.syncs[alias] == "" {
				return provision.Pending("not connected to %s yet", alias)
			}
		}
		return nil
	})
	if seen {
		n.err = nil
	}
	return n, n.err
}

func (n *observed) read(ctx context.Context) error {
	id, err := n.ledger.GetParticipantId(ctx)
	if err != nil {
		return fmt.Errorf("read the participant id: %w", err)
	}
	n.id = id.GetParticipantId()
	n.namespace = strings.TrimPrefix(n.id, "participant::")
	connected, err := n.ledger.ConnectedSynchronizersAll(ctx)
	if err != nil {
		return fmt.Errorf("list the connected synchronizers: %w", err)
	}
	for _, s := range connected {
		n.syncs[s.Alias] = s.ID
	}
	return nil
}

var errNotYet = provision.Pending("the ledger does not show it yet")

func reason(err error) string { return ledger.RedactJWTs(err.Error()) }

const (
	cannotReach = "cannot reach "
	undeclared  = ", which the LocalNet config does not declare"
)

func RepairedByProvisioning(id string, out check.Outcome) bool {
	ofNode := strings.HasPrefix(id, Prefix+"validator.") || strings.HasPrefix(id, Prefix+"connection.")
	return out.Status == types.CheckFail && !ofNode && !strings.HasPrefix(out.Message, cannotReach)
}

func Undeclared(out check.Outcome) bool {
	return strings.HasSuffix(out.Message, undeclared)
}

func unreachable(node string, err error) check.Outcome {
	return check.Fail(cannotReach+"%s", node).WithDetail(reason(err))
}

func (p *Provider) validator(ctx context.Context, node string) check.Outcome {
	v, err := p.clients.Validator(node)
	if err != nil {
		return check.Fail("no validator API for %s", node).WithDetail(reason(err))
	}
	if err := p.wait(ctx, v.Ready); err != nil {
		return check.Fail("the validator app is not ready").WithDetail(reason(err))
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
	var out check.Outcome
	_ = p.settle(ctx, func(ctx context.Context) error {
		out, err = p.hosting(ctx, n, ref)
		return err
	})
	return out
}

func (p *Provider) hosting(ctx context.Context, n *observed, ref provision.PartyRef) (check.Outcome, error) {
	id := ref.Hint + "::" + n.namespace
	details, err := n.ledger.GetParties(ctx, []string{id})
	if err != nil {
		return check.Fail("cannot look up %s", ref.Hint).WithDetail(reason(err)), err
	}
	local := false
	for _, d := range details {
		if d.GetParty() == id && d.GetIsLocal() {
			local = true
		}
	}
	if !local {
		return check.Fail("%s is not hosted on %s", ref.Hint, ref.Node).WithEvidence("party", id), errNotYet
	}
	hosted, err := n.ledger.ConnectedSynchronizersFor(ctx, id)
	if err != nil {
		return check.Fail("cannot list the synchronizers of %s", ref.Hint).WithDetail(reason(err)), err
	}
	var on, missing []string
	for _, sync := range p.syncNames(ref.Node) {
		alias := p.aliases[sync]
		if slices.ContainsFunc(hosted, func(s ledger.ConnectedSynchronizer) bool { return s.ID != "" && s.ID == n.syncs[alias] }) {
			on = append(on, alias)
			continue
		}
		missing = append(missing, alias)
		if n.syncs[alias] != "" {
			err = errNotYet
		}
	}
	if len(missing) > 0 {
		return check.Fail("%s is not on %s", ref.Hint, strings.Join(missing, ", ")).WithEvidence("party", id), err
	}
	return check.Pass("%s on %s", id, strings.Join(on, ", ")).WithEvidence("party", id), nil
}

func (p *Provider) user(ctx context.Context, u types.LocalNetConfigUserPlan) check.Outcome {
	n, err := p.node(ctx, u.Node)
	if err != nil {
		return unreachable(u.Node, err)
	}
	got, err := n.ledger.GetUser(ctx, u.ID)
	if err != nil {
		return check.Fail("user %s not found", u.ID).WithDetail(reason(err))
	}
	partyID := func(hint string) string { return hint + "::" + n.namespace }
	want, err := provision.DeclaredRights(u, partyID)
	if err != nil {
		return check.Fail("the declared rights are invalid").WithDetail(reason(err))
	}
	have, err := n.ledger.UserRights(ctx, u.ID)
	if err != nil {
		return check.Fail("cannot read the rights of %s", u.ID).WithDetail(reason(err))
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
		err = p.wait(ctx, func(ctx context.Context) error {
			users, err = v.WalletUsers(ctx)
			return err
		})
	}
	p.wallets[node] = walletSet{users: users, err: err}
	return users, err
}

func (p *Provider) walletOf(ctx context.Context, n *observed, w provision.WalletRef) (user, party string, err error) {
	party = w.Party + "::" + n.namespace
	primary := provision.PrimaryParties(n.ledger)
	if w.Implicit {
		user, _, err = provision.WalletHolder(ctx, p.plan, provision.PartyRef{Node: w.Node, Hint: w.Party}, party, primary)
		return user, party, err
	}
	party, err = provision.WalletParty(ctx, w.User, party, primary)
	return w.User, party, err
}

func (p *Provider) wallet(ctx context.Context, w provision.WalletRef) check.Outcome {
	n, err := p.node(ctx, w.Node)
	if err != nil {
		return unreachable(w.Node, err)
	}
	user, party, err := p.walletOf(ctx, n, w)
	if err != nil {
		return noWallet(w.Party, err)
	}
	if party == "" {
		return check.Skip("%s has no primary party, so it gets no wallet", user)
	}
	users, err := p.walletUsers(ctx, w.Node)
	if err != nil {
		return check.Fail("cannot list the wallet users of %s", w.Node).WithDetail(reason(err))
	}
	if !slices.Contains(users, user) {
		return check.Fail("%s has no wallet on %s", user, w.Node)
	}
	return check.Pass("%s is onboarded for %s", user, party)
}

func noWallet(hint string, err error) check.Outcome {
	return check.Fail("cannot find the wallet of %s", hint).WithDetail(reason(err))
}

func (p *Provider) balance(ctx context.Context, f types.LocalNetConfigPartyPlan) check.Outcome {
	want, ok := new(big.Rat).SetString(f.Amulets)
	if !ok {
		return check.Fail("amulets %q is not a decimal", f.Amulets)
	}
	n, err := p.node(ctx, f.Node)
	if err != nil {
		return unreachable(f.Node, err)
	}
	user, _, err := provision.WalletHolder(ctx, p.plan, provision.PartyRef{Node: f.Node, Hint: f.Hint}, f.Hint+"::"+n.namespace, provision.PrimaryParties(n.ledger))
	if err != nil {
		return noWallet(f.Hint, err)
	}
	w, err := p.clients.Wallet(f.Node, user)
	if err != nil {
		return check.Fail("no wallet API for %s", user).WithDetail(reason(err))
	}
	var raw string
	err = p.wait(ctx, func(ctx context.Context) error {
		raw, err = w.Balance(ctx)
		return err
	})
	if err != nil {
		return check.Fail("cannot read the balance of %s", user).WithDetail(reason(err))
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

func (p *Provider) packageDARs(name string) darSet {
	if d, ok := p.dars[name]; ok {
		return d
	}
	i := slices.IndexFunc(p.plan.Packages, func(pkg types.LocalNetConfigPackagePlan) bool { return pkg.Name == name })
	var set darSet
	if i < 0 {
		set.err = fmt.Errorf("the plan has no package %q", name)
	} else {
		set = p.openDARs(p.plan.Packages[i])
	}
	p.dars[name] = set
	return set
}

func (p *Provider) openDARs(pkg types.LocalNetConfigPackagePlan) darSet {
	if localnetconfig.SourceGone(pkg) {
		return p.provisionedDARs(pkg)
	}
	paths := []string{pkg.Path}
	if pkg.Source == localnetconfig.PackageSourceDaml {
		found, err := localnetconfig.DiscoverDARs(pkg.Path)
		if err != nil {
			return darSet{err: err}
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
			return darSet{err: fmt.Errorf("open %s: %w", path, err)}
		}
		out = append(out, d)
	}
	return darSet{dars: out}
}

func (p *Provider) provisionedDARs(pkg types.LocalNetConfigPackagePlan) darSet {
	set := darSet{gone: pkg.Path}
	for _, d := range p.opts.Provisioned[pkg.Name] {
		set.dars = append(set.dars, provision.DAR{Name: d.Name, Main: d.MainPackageID, Packages: d.PackageIDs})
	}
	if len(set.dars) == 0 {
		set.err = fmt.Errorf("%s is gone, and no up recorded the packages it uploaded from there", pkg.Path)
	}
	return set
}

func (d darSet) failure() check.Outcome {
	return check.Fail("cannot read the package's DARs").WithDetail(reason(d.err)).WithRemediation(d.repair()...)
}

func (d darSet) repair() []string {
	if d.gone != "" {
		return []string{"Put " + d.gone + " back, so that it can be uploaded again."}
	}
	return []string{"Build the project, or apply the LocalNet config again to build and upload it."}
}

func (d darSet) incomplete(format string, args ...any) check.Outcome {
	out := check.Fail(format, args...)
	if d.gone != "" {
		out = out.WithRemediation(d.repair()...)
	}
	return out
}

func (d darSet) pass(format string, args ...any) check.Outcome {
	out := check.Pass(format, args...)
	if d.gone != "" {
		out.Message += "; " + d.gone + " is gone, so this is what an earlier up uploaded from there"
	}
	return out
}

func (p *Provider) uploaded(ctx context.Context, pkg types.LocalNetConfigPackagePlan, node string) check.Outcome {
	set := p.packageDARs(pkg.Name)
	if set.err != nil {
		return set.failure()
	}
	n, err := p.node(ctx, node)
	if err != nil {
		return unreachable(node, err)
	}
	var missing []string
	for _, d := range set.dars {
		st, err := n.ledger.GetPackageStatus(ctx, d.Main)
		if err != nil {
			return check.Fail("cannot look up %s", d.Name).WithDetail(reason(err))
		}
		if st.GetPackageStatus() != lapiv2.PackageStatus_PACKAGE_STATUS_REGISTERED {
			missing = append(missing, d.Name+" ("+short(d.Main)+")")
		}
	}
	if len(missing) > 0 {
		return set.incomplete("not uploaded: %s", strings.Join(missing, ", "))
	}
	return set.pass("%d %s uploaded", len(set.dars), plural(len(set.dars), "DAR", "DARs"))
}

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func (p *Provider) vettedOn(ctx context.Context, n *observed, pkg, node string, dars []provision.DAR) (map[string]map[string]bool, error) {
	key := pkg + "\x00" + node
	if v, ok := p.vetted[key]; ok {
		return v.bySync, v.err
	}
	var ids []string
	for _, d := range dars {
		ids = append(ids, d.Packages...)
	}
	var bySync map[string]map[string]bool
	err := p.settle(ctx, func(ctx context.Context) error {
		read, err := p.readVetted(ctx, n, ids)
		if err != nil {
			return err
		}
		bySync = read
		for _, c := range p.plan.Vetting {
			sync := n.syncs[p.aliases[c.Synchronizer]]
			if c.Package == pkg && c.Node == node && sync != "" && slices.ContainsFunc(ids, func(id string) bool { return !read[sync][id] }) {
				return errNotYet
			}
		}
		return nil
	})
	if bySync != nil {
		err = nil
	}
	p.vetted[key] = vetRows{bySync: bySync, err: err}
	return bySync, err
}

func (p *Provider) readVetted(ctx context.Context, n *observed, ids []string) (map[string]map[string]bool, error) {
	rows, err := n.ledger.ListVettedPackages(ctx, ledger.VettedPackagesFilter{PackageIDs: ids, ParticipantIDs: []string{n.id}})
	if err != nil {
		return nil, err
	}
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
	return bySync, nil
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

func (p *Provider) vettingState(ctx context.Context, pkg, node string) (*observed, darSet, map[string]map[string]bool, *check.Outcome) {
	set := p.packageDARs(pkg)
	if set.err != nil {
		failed := set.failure()
		return nil, set, nil, &failed
	}
	n, err := p.node(ctx, node)
	if err != nil {
		failed := unreachable(node, err)
		return nil, set, nil, &failed
	}
	bySync, err := p.vettedOn(ctx, n, pkg, node, set.dars)
	if err != nil {
		failed := check.Fail("cannot list the vetted packages").WithDetail(reason(err))
		return nil, set, nil, &failed
	}
	return n, set, bySync, nil
}

func (p *Provider) vetting(ctx context.Context, cell types.LocalNetConfigVetCell) check.Outcome {
	n, set, bySync, failed := p.vettingState(ctx, cell.Package, cell.Node)
	if failed != nil {
		return *failed
	}
	alias := p.aliases[cell.Synchronizer]
	sync := n.syncs[alias]
	if sync == "" {
		return check.Fail("%s is not connected to %s", cell.Node, alias)
	}
	var missing, all int
	for _, d := range set.dars {
		for _, id := range d.Packages {
			all++
			if !bySync[sync][id] {
				missing++
			}
		}
	}
	if missing > 0 {
		return set.incomplete("%d of %d packages are not vetted on %s", missing, all, alias)
	}
	return set.pass("%d packages vetted on %s", all, alias)
}

func (p *Provider) neededBy(node, sync, main string) string {
	for _, c := range p.plan.Vetting {
		if c.Node == node && c.Synchronizer == sync && slices.ContainsFunc(p.packageDARs(c.Package).dars, func(d provision.DAR) bool { return slices.Contains(d.Packages, main) }) {
			return c.Package
		}
	}
	return ""
}

func (p *Provider) undeclaredVetting(ctx context.Context, pkg, node, syncName string) check.Outcome {
	n, set, bySync, failed := p.vettingState(ctx, pkg, node)
	if failed != nil {
		return *failed
	}
	alias := p.aliases[syncName]
	sync := n.syncs[alias]
	var fixes []string
	dependent := ""
	for _, d := range set.dars {
		if sync == "" || !bySync[sync][d.Main] {
			continue
		}
		if by := p.neededBy(node, syncName, d.Main); by != "" {
			dependent = by
			continue
		}
		if len(n.syncs) == 1 {
			fixes = append(fixes, fmt.Sprintf("canton-devkit localnet dar remove %s --instance %s --participant %s", d.Main, p.opts.Instance, node))
		} else {
			fixes = append(fixes, fmt.Sprintf("Declare the vetting of %s in the file, or revoke it on %s with the Admin API of %s.", d.Name, alias, node))
		}
	}
	switch {
	case len(fixes) == 0 && dependent != "":
		return check.Pass("vetted on %s as a dependency of %s", alias, dependent)
	case len(fixes) == 0:
		return check.Pass("not vetted on %s, as declared", alias)
	}
	out := check.Warn("vetted on %s"+undeclared, alias).WithRemediation(fixes...)
	if p.opts.StrictVetting {
		out.Status = types.CheckFail
	}
	return out
}
