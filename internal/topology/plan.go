package topology

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
)

const (
	OriginUpstream    = "upstream"
	OriginGenerated   = "generated"
	NodeKindSV        = "sv"
	NodeKindValidator = "validator"
	PackageSourceDAR  = "dar"
	PackageSourceDaml = "project"
)

var upstreamValidators = []string{AppProvider, AppUser}

type PlanInput struct {
	Instance string
	Dirs     []string
	Prior    *types.TopologyPlan
}

type planner struct {
	collector
	f     *File
	in    PlanInput
	plan  *types.TopologyPlan
	nodes map[string]*types.TopologyNode
}

func NewPlan(f *File, in PlanInput) (*types.TopologyPlan, []Issue) {
	n := Normalize(f)
	defaultVersion, _ := DefaultSpliceVersion()
	p := &planner{
		collector: collector{positions: f.positions},
		f:         n,
		in:        in,
		nodes:     map[string]*types.TopologyNode{},
		plan: &types.TopologyPlan{
			Instance:      cmp.Or(in.Instance, n.Name),
			SpliceVersion: cmp.Or(n.SpliceVersion, defaultVersion),
			BasePort:      n.BasePort,
			Parties:       []types.TopologyPartyPlan{},
			Users:         []types.TopologyUserPlan{},
			Packages:      []types.TopologyPackagePlan{},
			Vetting:       []types.TopologyVetCell{},
			Databases:     []string{},
		},
	}
	p.upstreamRoles()
	p.addNodes()
	p.addSynchronizers()
	p.checkPorts()
	p.addPartiesAndUsers()
	p.addPackages()
	p.plan.Memory = estimateMemory(p.plan)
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
	p.plan.UpstreamRoles = []types.TopologyUpstreamRole{{Name: SVName, On: true}}
	for _, role := range upstreamValidators {
		p.plan.UpstreamRoles = append(p.plan.UpstreamRoles, types.TopologyUpstreamRole{Name: role, On: slices.Contains(names, role)})
	}
}

func priorSlots[T any](items []T, name func(T) string, slot func(T) int) map[string]int {
	out := map[string]int{}
	for _, it := range items {
		out[name(it)] = slot(it)
	}
	return out
}

func connections(conns []Connection) []types.TopologyConnection {
	out := []types.TopologyConnection{{Synchronizer: GlobalSynchronizer, Priority: 0}}
	for _, c := range conns {
		out = append(out, types.TopologyConnection{Synchronizer: c.Name, Priority: *c.Priority})
	}
	return out
}

func (p *planner) addNodes() {
	var svConns []Connection
	if p.f.SV != nil {
		svConns = p.f.SV.Synchronizers
	}
	p.plan.Nodes = append(p.plan.Nodes, types.TopologyNode{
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
	var prior map[string]int
	if p.in.Prior != nil {
		prior = priorSlots(p.in.Prior.Nodes, func(n types.TopologyNode) string { return n.Name }, func(n types.TopologyNode) int { return n.Slot })
	}
	slots := assignSlots(generated, prior)
	for _, v := range p.f.Validators.List {
		node := types.TopologyNode{Name: v.Name, Kind: NodeKindValidator, Synchronizers: connections(v.Synchronizers)}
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
		if slices.ContainsFunc(n.Synchronizers, func(c types.TopologyConnection) bool { return c.Synchronizer == sync }) {
			out = append(out, n.Name)
		}
	}
	return out
}

func (p *planner) addSynchronizers() {
	p.plan.Synchronizers = []types.TopologySynchronizer{{
		Name: GlobalSynchronizer, Alias: GlobalSynchronizer, Origin: OriginUpstream, Members: p.members(GlobalSynchronizer),
	}}
	var generated []string
	for _, s := range p.f.DedicatedSynchronizers {
		if s.Name != AppSynchronizer {
			generated = append(generated, s.Name)
		}
	}
	var prior map[string]int
	if p.in.Prior != nil {
		prior = priorSlots(p.in.Prior.Synchronizers, func(s types.TopologySynchronizer) string { return s.Name }, func(s types.TopologySynchronizer) int { return s.Slot })
	}
	slots := assignSlots(generated, prior)
	for _, s := range p.f.DedicatedSynchronizers {
		sync := types.TopologySynchronizer{Name: s.Name, Alias: s.Alias, Members: p.members(s.Name)}
		if slot, ok := slots[s.Name]; ok {
			ports := SyncPortsFor(slot)
			sync.Origin = OriginGenerated
			sync.Slot = slot
			sync.Sequencer = s.Alias + "-sequencer"
			sync.Mediator = s.Alias + "-mediator"
			sync.Databases = []string{"devkit-sequencer-" + s.Alias, "devkit-mediator-" + s.Alias}
			sync.Ports = &ports
			p.plan.Databases = append(p.plan.Databases, sync.Databases...)
		} else {
			sync.Origin = OriginUpstream
			sync.Sequencer = "app-sequencer"
			sync.Mediator = "app-mediator"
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
			p.plan.Parties = append(p.plan.Parties, types.TopologyPartyPlan{
				Node: v.Name, Hint: party.Hint, Amulets: string(party.Amulets), Synchronizers: p.syncNames(v.Name),
			})
		}
		for _, u := range v.Users {
			user := types.TopologyUserPlan{Node: v.Name, ID: u.ID, PrimaryParty: u.PrimaryParty, Rights: rightStrings(u.Rights), Parties: []types.TopologyUserPartyPlan{}}
			for _, up := range u.Parties {
				user.Parties = append(user.Parties, types.TopologyUserPartyPlan{Hint: up.Hint, Rights: rightStrings(up.Rights)})
			}
			p.plan.Users = append(p.plan.Users, user)
		}
	}
}

func (p *planner) resolve(rel string) string {
	if filepath.IsAbs(rel) {
		return rel
	}
	for _, dir := range p.in.Dirs {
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
		plan := types.TopologyPackagePlan{Name: pkg.Name, UploadTo: pkg.UploadTo, DARs: []types.TopologyDAR{}}
		if pkg.DAR != "" {
			plan.Source = PackageSourceDAR
			plan.Path = p.resolve(pkg.DAR)
			plan.DARs = append(plan.DARs, types.TopologyDAR{Name: darStem(pkg.DAR), Path: plan.Path, Exists: fileExists(plan.Path)})
		} else {
			plan.Source = PackageSourceDaml
			plan.Path = p.resolve(pkg.Project)
			plan.Name = cmp.Or(plan.Name, filepath.Base(plan.Path))
			if len(p.in.Dirs) > 0 {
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
				p.plan.Vetting = append(p.plan.Vetting, types.TopologyVetCell{Package: plan.Name, Node: node, Synchronizer: sync})
			}
		}
	}
}

func (p *planner) upstreamEquivalent() bool {
	for _, n := range p.plan.Nodes {
		if n.Origin == OriginGenerated || (n.Kind == NodeKindSV && len(n.Synchronizers) > 1) {
			return false
		}
		for _, c := range n.Synchronizers {
			if c.Priority != 0 {
				return false
			}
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

func PlanDigest(plan *types.TopologyPlan) string {
	c := *plan
	c.Digest = ""
	c.Memory = types.TopologyMemory{}
	c.Packages = make([]types.TopologyPackagePlan, len(plan.Packages))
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

func ImplicitPlan(state *registry.State) *types.TopologyPlan {
	f, _ := Builtin(implicitProfile(state))
	f.SpliceVersion = state.SpliceVersion
	plan, _ := NewPlan(f, PlanInput{Instance: state.Name})
	return plan
}

func ImplicitYAML(state *registry.State) []byte {
	data, _ := BuiltinYAML(implicitProfile(state))
	head := "version: 1\nname: " + state.Name + "\n"
	if state.SpliceVersion != "" {
		head += "spliceVersion: " + state.SpliceVersion + "\n"
	}
	return bytes.Replace(data, []byte("version: 1\n"), []byte(head), 1)
}
