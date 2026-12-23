package localnetconfig

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

const (
	OriginUpstream    = "upstream"
	OriginGenerated   = "generated"
	NodeKindSV        = "sv"
	NodeKindValidator = "validator"
	PackageSourceDAR  = "dar"
	PackageSourceDaml = "project"
	appSequencer      = "app-sequencer"
	appMediator       = "app-mediator"
)

var upstreamValidators = []string{AppProvider, AppUser}

type PlanInput struct {
	Instance string
	Dirs     []string
	Prior    *types.LocalNetConfigPlan

	Unfinished  []*types.LocalNetConfigPlan
	Provisioned []types.LocalNetConfigPackagePlan
}

func (in PlanInput) earlier() []*types.LocalNetConfigPlan {
	if in.Prior == nil {
		return slices.Clone(in.Unfinished)
	}
	return append([]*types.LocalNetConfigPlan{in.Prior}, in.Unfinished...)
}

type planner struct {
	collector
	f     *File
	in    PlanInput
	plan  *types.LocalNetConfigPlan
	nodes map[string]*types.LocalNetConfigNode
}

func NewPlan(f *File, in PlanInput) (*types.LocalNetConfigPlan, []Issue) {
	n := Normalize(f)
	defaultVersion, _ := DefaultSpliceVersion()
	p := &planner{
		collector: collector{positions: f.positions},
		f:         n,
		in:        in,
		nodes:     map[string]*types.LocalNetConfigNode{},
		plan: &types.LocalNetConfigPlan{
			Instance:      cmp.Or(in.Instance, n.Name),
			SpliceVersion: cmp.Or(n.SpliceVersion, defaultVersion),
			BasePort:      n.BasePort,
			Parties:       []types.LocalNetConfigPartyPlan{},
			Users:         []types.LocalNetConfigUserPlan{},
			Packages:      []types.LocalNetConfigPackagePlan{},
			Vetting:       []types.LocalNetConfigVetCell{},
			Databases:     []string{},
		},
	}
	p.upstreamRoles()
	p.addNodes()
	p.addSynchronizers()
	p.checkPorts()
	p.addPartiesAndUsers()
	p.addPackages()
	p.plan.Memory = EstimateMemory(p.plan)
	p.plan.UpstreamEquivalent = p.upstreamEquivalent()
	slices.Sort(p.plan.Databases)
	p.plan.Digest = PlanDigest(p.plan)
	return p.plan, p.sorted()
}

func DefaultSpliceVersion() (string, bool) {
	return newestIn(splice.Supported(), qualifiedVersions)
}

func newestIn(catalogued, set []string) (string, bool) {
	for i := len(catalogued) - 1; i >= 0; i-- {
		if slices.Contains(set, catalogued[i]) {
			return catalogued[i], true
		}
	}
	return "", false
}

func (p *planner) validatorNames() []string {
	names := make([]string, 0, len(p.f.Validators.List))
	for _, v := range p.f.Validators.List {
		names = append(names, v.Name)
	}
	return names
}

func (p *planner) upstreamRoles() {
	names := p.validatorNames()
	p.plan.UpstreamRoles = []types.LocalNetConfigUpstreamRole{{Name: SVName, On: true}}
	for _, role := range upstreamValidators {
		p.plan.UpstreamRoles = append(p.plan.UpstreamRoles, types.LocalNetConfigUpstreamRole{Name: role, On: slices.Contains(names, role)})
	}
}

func priorSlots[T any](plans []*types.LocalNetConfigPlan, items func(*types.LocalNetConfigPlan) []T, slot func(T) (string, int)) map[string]int {
	out := map[string]int{}
	for _, plan := range plans {
		for _, it := range items(plan) {
			name, n := slot(it)
			if _, ok := out[name]; !ok {
				out[name] = n
			}
		}
	}
	return out
}

func connections(conns []Connection) []types.LocalNetConfigConnection {
	out := []types.LocalNetConfigConnection{{Synchronizer: GlobalSynchronizer, Priority: 0}}
	for _, c := range conns {
		out = append(out, types.LocalNetConfigConnection{Synchronizer: c.Name, Priority: *c.Priority})
	}
	return out
}

func (p *planner) addNodes() {
	var svConns []Connection
	if p.f.SV != nil {
		svConns = p.f.SV.Synchronizers
	}
	p.plan.Nodes = append(p.plan.Nodes, types.LocalNetConfigNode{
		Name:          SVName,
		Kind:          NodeKindSV,
		Origin:        OriginUpstream,
		Synchronizers: connections(svConns),
		Ports:         UpstreamPorts(SVName),
		HostPorts:     UpstreamHostPorts(p.plan.BasePort, SVName),
	})
	var generated []string
	for _, name := range p.validatorNames() {
		if !slices.Contains(upstreamValidators, name) {
			generated = append(generated, name)
		}
	}
	slots := assignSlots(generated, priorSlots(p.in.earlier(),
		func(plan *types.LocalNetConfigPlan) []types.LocalNetConfigNode { return plan.Nodes },
		func(n types.LocalNetConfigNode) (string, int) { return n.Name, n.Slot }))
	for _, v := range p.f.Validators.List {
		node := types.LocalNetConfigNode{Name: v.Name, Kind: NodeKindValidator, Synchronizers: connections(v.Synchronizers)}
		if slot, ok := slots[v.Name]; ok {
			node.Origin = OriginGenerated
			node.Slot = slot
			node.Ports = ValidatorPorts(slot)
			node.HostPorts = ValidatorHostPorts(p.plan.BasePort, slot)
			node.Databases = []string{"participant-" + v.Name, "validator-" + v.Name}
			p.plan.Databases = append(p.plan.Databases, node.Databases...)
		} else {
			node.Origin = OriginUpstream
			node.Ports = UpstreamPorts(v.Name)
			node.HostPorts = UpstreamHostPorts(p.plan.BasePort, v.Name)
		}
		p.plan.Nodes = append(p.plan.Nodes, node)
	}
	for i := range p.plan.Nodes {
		p.nodes[p.plan.Nodes[i].Name] = &p.plan.Nodes[i]
	}
}

func (p *planner) members(sync string) []string {
	out := []string{}
	for _, n := range p.plan.Nodes {
		if slices.ContainsFunc(n.Synchronizers, func(c types.LocalNetConfigConnection) bool { return c.Synchronizer == sync }) {
			out = append(out, n.Name)
		}
	}
	return out
}

func sequencerNode(alias string) string { return alias + "-sequencer" }

func mediatorNode(alias string) string { return alias + "-mediator" }

func (p *planner) addSynchronizers() {
	p.plan.Synchronizers = []types.LocalNetConfigSynchronizer{{
		Name: GlobalSynchronizer, Alias: GlobalSynchronizer, Origin: OriginUpstream, Members: p.members(GlobalSynchronizer),
	}}
	var generated []string
	for _, s := range p.f.DedicatedSynchronizers {
		if s.Name != AppSynchronizer {
			generated = append(generated, s.Name)
		}
	}
	slots := assignSlots(generated, priorSlots(p.in.earlier(),
		func(plan *types.LocalNetConfigPlan) []types.LocalNetConfigSynchronizer { return plan.Synchronizers },
		func(s types.LocalNetConfigSynchronizer) (string, int) { return s.Name, s.Slot }))
	for _, s := range p.f.DedicatedSynchronizers {
		sync := types.LocalNetConfigSynchronizer{Name: s.Name, Alias: s.Alias, Members: p.members(s.Name)}
		if slot, ok := slots[s.Name]; ok {
			ports := SyncPortsFor(slot)
			sync.Origin = OriginGenerated
			sync.Slot = slot
			sync.Sequencer = sequencerNode(s.Alias)
			sync.Mediator = mediatorNode(s.Alias)
			sync.Databases = []string{"devkit-sequencer-" + s.Alias, "devkit-mediator-" + s.Alias}
			sync.Ports = &ports
			p.plan.Databases = append(p.plan.Databases, sync.Databases...)
		} else {
			sync.Origin = OriginUpstream
			sync.Sequencer = appSequencer
			sync.Mediator = appMediator
		}
		p.plan.Synchronizers = append(p.plan.Synchronizers, sync)
	}
}

func (p *planner) syncNames(node string) []string {
	var out []string
	for _, c := range p.nodes[node].Synchronizers {
		out = append(out, c.Synchronizer)
	}
	return out
}

func rightStrings[S ~string](rights []S) []string {
	out := make([]string, len(rights))
	for i, r := range rights {
		out[i] = string(r)
	}
	return out
}

func (p *planner) addPartiesAndUsers() {
	for _, v := range p.f.Validators.List {
		for _, party := range v.Parties {
			p.plan.Parties = append(p.plan.Parties, types.LocalNetConfigPartyPlan{
				Node: v.Name, Hint: party.Hint, Amulets: string(party.Amulets), Synchronizers: p.syncNames(v.Name),
			})
		}
		for _, u := range v.Users {
			user := types.LocalNetConfigUserPlan{Node: v.Name, ID: u.ID, PrimaryParty: u.PrimaryParty, Rights: rightStrings(u.Rights), Parties: []types.LocalNetConfigUserPartyPlan{}}
			for _, up := range u.Parties {
				user.Parties = append(user.Parties, types.LocalNetConfigUserPartyPlan{Hint: up.Hint, Rights: rightStrings(up.Rights)})
			}
			p.plan.Users = append(p.plan.Users, user)
		}
	}
}

func resolvePath(dirs []string, rel string) string {
	if filepath.IsAbs(rel) {
		return rel
	}
	for _, dir := range dirs {
		candidate := filepath.Join(dir, rel)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return rel
}

func (p *planner) syncOrder() []string {
	order := []string{GlobalSynchronizer}
	for _, s := range p.f.DedicatedSynchronizers {
		order = append(order, s.Name)
	}
	return order
}

func (p *planner) addPackages() {
	for i, pkg := range p.f.Packages.List {
		plan := types.LocalNetConfigPackagePlan{Name: packageName(pkg, p.in.Dirs), UploadTo: pkg.UploadTo, DARs: []types.LocalNetConfigDAR{}}
		was, gone := p.goneSource(pkg)
		if gone {
			plan.Name, plan.Source, plan.Path = cmp.Or(pkg.Name, was.Name), was.Source, was.Path
			for _, d := range was.DARs {
				d.Exists = false
				plan.DARs = append(plan.DARs, d)
			}
		} else if pkg.DAR != "" {
			plan.Source = PackageSourceDAR
			plan.Path = resolvePath(p.in.Dirs, pkg.DAR)
			plan.DARs = append(plan.DARs, types.LocalNetConfigDAR{Name: darStem(pkg.DAR), Path: plan.Path, Exists: fileExists(plan.Path)})
		} else {
			plan.Source = PackageSourceDaml
			plan.Path = resolvePath(p.in.Dirs, pkg.Project)
			if canLocate(p.in.Dirs, pkg.Project) {
				dars, err := DiscoverDARs(plan.Path)
				if err != nil {
					p.errorf(itemPath("packages", i)+".project", CodeInvalid, "%s", err)
				}
				plan.DARs = append(plan.DARs, dars...)
			}
		}
		p.plan.Packages = append(p.plan.Packages, plan)
		for _, sync := range p.syncOrder() {
			for _, node := range pkg.Vet[sync] {
				p.plan.Vetting = append(p.plan.Vetting, types.LocalNetConfigVetCell{Package: plan.Name, Node: node, Synchronizer: sync})
			}
		}
		if gone {
			p.keepPackage(itemPath("packages", i), was, plan)
		}
	}
}

func (p *planner) goneSource(pkg Package) (types.LocalNetConfigPackagePlan, bool) {
	source, path := PackageSourceDAR, pkg.DAR
	if path == "" {
		source, path = PackageSourceDaml, pkg.Project
	}
	was, ok := provisionedAt(p.in.Provisioned, p.in.Dirs, source, path)
	return was, ok && p.in.Prior != nil && !slices.ContainsFunc(candidatePaths(p.in.Dirs, path), func(c string) bool {
		return !SourceGone(types.LocalNetConfigPackagePlan{Source: source, Path: c})
	})
}

func (p *planner) keepPackage(path string, was, now types.LocalNetConfigPackagePlan) {
	if needs := notYetProvisioned(was, p.in.Prior, now, p.plan); len(needs) > 0 {
		p.errorf(path, CodeNotFound, "%s is gone, and DevKit needs it to %s", was.Path, strings.Join(needs, " and to "))
		return
	}
	p.warnf(path, CodeNotFound, "%s is gone; package %s stays as the last up left it", was.Path, now.Name)
}

func (p *planner) upstreamEquivalent() bool {
	for _, plan := range append(p.in.earlier(), p.plan) {
		if hasPriority(plan.Nodes) {
			return false
		}
	}
	for _, n := range p.plan.Nodes {
		if n.Origin == OriginGenerated || (n.Kind == NodeKindSV && len(n.Synchronizers) > 1) {
			return false
		}
	}
	for _, r := range p.plan.UpstreamRoles {
		if !r.On {
			return false
		}
	}
	for _, s := range p.plan.Synchronizers {
		if s.Origin == OriginGenerated || (s.Name == AppSynchronizer && !slices.Equal(s.Members, upstreamValidators)) {
			return false
		}
	}
	return true
}

func hasPriority(nodes []types.LocalNetConfigNode) bool {
	for _, n := range nodes {
		for _, c := range n.Synchronizers {
			if c.Priority != 0 {
				return true
			}
		}
	}
	return false
}

func PlanDigest(plan *types.LocalNetConfigPlan) string {
	c := *plan
	c.Digest = ""
	c.Memory = types.LocalNetConfigMemory{}
	c.Packages = make([]types.LocalNetConfigPackagePlan, len(plan.Packages))
	for i, pkg := range plan.Packages {
		pkg.DARs = slices.Clone(pkg.DARs)
		for j := range pkg.DARs {
			pkg.DARs[j].Exists = false
		}
		c.Packages[i] = pkg
	}
	data, _ := json.Marshal(c)
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func implicitProfile(state *registry.State) string {
	if state.Topology != nil && state.Topology.Profile == registry.TopologyProfileMultiSync {
		return registry.TopologyProfileMultiSync
	}
	return registry.TopologyProfileDefault
}

func ImplicitPlan(state *registry.State) *types.LocalNetConfigPlan {
	f, _ := Builtin(implicitProfile(state))
	f.SpliceVersion = state.SpliceVersion
	plan, _ := NewPlan(f, PlanInput{Instance: state.Name})
	return plan
}

func ImplicitYAML(state *registry.State) ([]byte, error) {
	data, _ := BuiltinYAML(implicitProfile(state))
	head := "version: 1\nname: " + state.Name + "\n"
	if state.SpliceVersion != "" {
		head += "spliceVersion: " + state.SpliceVersion + "\n"
	}
	data = append(bytes.Replace(data, []byte("version: 1\n"), []byte(head), 1), "packages: []\n"...)
	f, _ := Parse(data)
	for _, i := range Validate(f, ValidateEnv{}) {
		if i.Severity == SeverityError {
			return nil, fmt.Errorf("%w: %s: %s", ErrNoImplicit, i.Path, i.Message)
		}
	}
	return data, nil
}
