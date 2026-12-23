package localnetconfig

import (
	"math/big"
	"slices"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

const (
	ChangeNone      = "none"
	ChangeProvision = "provision"
	ChangeRestart   = "restart"
	ChangeRecreate  = "recreate"
)

const (
	BasisInferred = "inferred"
	BasisSaved    = "saved"
)

var changeClasses = []string{ChangeNone, ChangeProvision, ChangeRestart, ChangeRecreate}

type differ struct {
	items []types.LocalNetConfigChange
}

func (d *differ) add(class, path, before, after, reason string) {
	d.items = append(d.items, types.LocalNetConfigChange{Class: class, Path: path, Before: before, After: after, Reason: reason})
}

func Diff(instance, basis string, prev, next *types.LocalNetConfigPlan) types.LocalNetConfigChanges {
	d := &differ{}
	if prev.Digest != next.Digest {
		if prev.SpliceVersion != next.SpliceVersion {
			d.add(ChangeRecreate, "spliceVersion", prev.SpliceVersion, next.SpliceVersion, "changes the Splice version")
		}
		if prev.BasePort != next.BasePort {
			d.add(ChangeRecreate, "basePort", strconv.Itoa(prev.BasePort), strconv.Itoa(next.BasePort), "moves the published ports")
		}
		d.nodes(prev.Nodes, next.Nodes)
		d.synchronizers(prev.Synchronizers, next.Synchronizers)
		d.parties(prev.Parties, next.Parties)
		d.users(prev.Users, next.Users)
		d.packages(prev, next)
	}
	out := types.LocalNetConfigChanges{Instance: instance, Basis: basis, Items: d.items}
	if out.Items == nil {
		out.Items = []types.LocalNetConfigChange{}
	}
	out.Class = strictest(out.Items)
	return out
}

func strictest(items []types.LocalNetConfigChange) string {
	class := ChangeNone
	for _, it := range items {
		if slices.Index(changeClasses, it.Class) > slices.Index(changeClasses, class) {
			class = it.Class
		}
	}
	return class
}

func Changes(instance, basis string, prev *types.LocalNetConfigPlan, unfinished []*types.LocalNetConfigPlan, next *types.LocalNetConfigPlan) *types.LocalNetConfigChanges {
	neverApplied := prev == nil
	if neverApplied {
		basis, prev = BasisSaved, next
	}
	out := DiffUnfinished(instance, basis, prev, unfinished, next)
	if neverApplied {
		out.Items = slices.DeleteFunc(out.Items, func(c types.LocalNetConfigChange) bool { return c.Class != ChangeRecreate })
		if len(out.Items) == 0 {
			return nil
		}
	}
	return &out
}

func DiffUnfinished(instance, basis string, prev *types.LocalNetConfigPlan, unfinished []*types.LocalNetConfigPlan, next *types.LocalNetConfigPlan) types.LocalNetConfigChanges {
	out := Diff(instance, basis, prev, next)
	for _, u := range unfinished {
		d := &differ{}
		if u.SpliceVersion != next.SpliceVersion {
			d.add(ChangeRecreate, "spliceVersion", u.SpliceVersion, next.SpliceVersion, "changes the Splice version")
		}
		d.nodes(u.Nodes, next.Nodes)
		d.synchronizers(u.Synchronizers, next.Synchronizers)
		for _, it := range d.items {
			if slices.ContainsFunc(out.Items, func(c types.LocalNetConfigChange) bool { return c.Path == it.Path }) {
				continue
			}
			if it.Before != "" {
				it.Reason += ", which an up that did not finish declared"
			}
			out.Items = append(out.Items, it)
		}
	}
	out.Class = strictest(out.Items)
	return out
}

func index[T any](items []T, key func(T) string) map[string]T {
	out := make(map[string]T, len(items))
	for _, it := range items {
		out[key(it)] = it
	}
	return out
}

func missing(from, in []string) []string {
	var out []string
	for _, s := range from {
		if !slices.Contains(in, s) {
			out = append(out, s)
		}
	}
	return out
}

func nodePath(name string) string {
	if name == SVName {
		return SVName
	}
	return childPath("validators", name)
}

func (d *differ) nodes(prev, next []types.LocalNetConfigNode) {
	before := index(prev, func(n types.LocalNetConfigNode) string { return n.Name })
	after := index(next, func(n types.LocalNetConfigNode) string { return n.Name })
	for _, n := range prev {
		if _, ok := after[n.Name]; !ok {
			d.add(ChangeRecreate, nodePath(n.Name), n.Name, "", "removes validator "+n.Name)
		}
	}
	for _, n := range next {
		old, ok := before[n.Name]
		if !ok {
			d.add(ChangeRestart, nodePath(n.Name), "", n.Name, "adds validator "+n.Name)
			continue
		}
		was := index(old.Synchronizers, func(c types.LocalNetConfigConnection) string { return c.Synchronizer })
		now := index(n.Synchronizers, func(c types.LocalNetConfigConnection) string { return c.Synchronizer })
		for _, c := range old.Synchronizers {
			if _, ok := now[c.Synchronizer]; !ok {
				d.add(ChangeRecreate, nodePath(n.Name)+".synchronizers."+c.Synchronizer, c.Synchronizer, "", "disconnects "+n.Name+" from "+c.Synchronizer)
			}
		}
		for _, c := range n.Synchronizers {
			p := nodePath(n.Name) + ".synchronizers." + c.Synchronizer
			switch prior, ok := was[c.Synchronizer]; {
			case !ok:
				d.add(ChangeRestart, p, "", c.Synchronizer, "connects "+n.Name+" to "+c.Synchronizer)
			case prior.Priority != c.Priority:
				d.add(ChangeRestart, p+".priority", strconv.Itoa(prior.Priority), strconv.Itoa(c.Priority), "changes a connection priority")
			}
		}
	}
}

func (d *differ) synchronizers(prev, next []types.LocalNetConfigSynchronizer) {
	before := index(prev, func(s types.LocalNetConfigSynchronizer) string { return s.Name })
	after := index(next, func(s types.LocalNetConfigSynchronizer) string { return s.Name })
	for _, s := range prev {
		if _, ok := after[s.Name]; !ok {
			d.add(ChangeRecreate, childPath("dedicatedSynchronizers", s.Name), s.Name, "", "removes synchronizer "+s.Name)
		}
	}
	for _, s := range next {
		p := childPath("dedicatedSynchronizers", s.Name)
		switch old, ok := before[s.Name]; {
		case !ok:
			d.add(ChangeRestart, p, "", s.Name, "adds synchronizer "+s.Name)
		case old.Alias != s.Alias:
			d.add(ChangeRecreate, p+".alias", old.Alias, s.Alias, "renames the synchronizer alias")
		}
	}
}

func amount(s string) *big.Rat {
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return new(big.Rat)
	}
	return r
}

func partyKey(p types.LocalNetConfigPartyPlan) string { return p.Node + "/" + p.Hint }

func (d *differ) parties(prev, next []types.LocalNetConfigPartyPlan) {
	before := index(prev, partyKey)
	after := index(next, partyKey)
	for _, p := range prev {
		if _, ok := after[partyKey(p)]; !ok {
			d.add(ChangeRecreate, nodePath(p.Node)+".parties."+p.Hint, p.Hint, "", "removes party "+p.Hint)
		}
	}
	for _, p := range next {
		path := nodePath(p.Node) + ".parties." + p.Hint
		old, ok := before[partyKey(p)]
		if !ok {
			d.add(ChangeProvision, path, "", p.Hint, "adds party "+p.Hint)
			continue
		}
		switch amount(p.Amulets).Cmp(amount(old.Amulets)) {
		case 1:
			d.add(ChangeProvision, path+".amulets", old.Amulets, p.Amulets, "raises the Amulet balance")
		case -1:
			d.add(ChangeRecreate, path+".amulets", old.Amulets, p.Amulets, "lowers the Amulet balance")
		}
	}
}

func userKey(u types.LocalNetConfigUserPlan) string { return u.Node + "/" + u.ID }

func (d *differ) rights(path string, before, after []string) {
	for _, r := range missing(before, after) {
		d.add(ChangeNone, path, r, "", "no longer declares "+r+"; the existing grant stays")
	}
	for _, r := range missing(after, before) {
		d.add(ChangeProvision, path, "", r, "grants "+r)
	}
}

func (d *differ) users(prev, next []types.LocalNetConfigUserPlan) {
	before := index(prev, userKey)
	after := index(next, userKey)
	for _, u := range prev {
		if _, ok := after[userKey(u)]; !ok {
			d.add(ChangeRecreate, nodePath(u.Node)+".users."+u.ID, u.ID, "", "removes user "+u.ID)
		}
	}
	for _, u := range next {
		path := nodePath(u.Node) + ".users." + u.ID
		old, ok := before[userKey(u)]
		if !ok {
			d.add(ChangeProvision, path, "", u.ID, "adds user "+u.ID)
			continue
		}
		if old.PrimaryParty != u.PrimaryParty {
			d.add(ChangeNone, path+".primaryParty", old.PrimaryParty, u.PrimaryParty, "keeps the existing primary party")
		}
		d.rights(path+".rights", old.Rights, u.Rights)
		oldParties := index(old.Parties, func(p types.LocalNetConfigUserPartyPlan) string { return p.Hint })
		newParties := index(u.Parties, func(p types.LocalNetConfigUserPartyPlan) string { return p.Hint })
		for _, p := range old.Parties {
			if _, ok := newParties[p.Hint]; !ok {
				d.add(ChangeNone, path+".parties."+p.Hint, p.Hint, "", "no longer declares rights on "+p.Hint+"; the existing grants stay")
			}
		}
		for _, p := range u.Parties {
			if prior, ok := oldParties[p.Hint]; ok {
				d.rights(path+".parties."+p.Hint+".rights", prior.Rights, p.Rights)
			} else {
				d.add(ChangeProvision, path+".parties."+p.Hint, "", p.Hint, "gives the user rights on "+p.Hint)
			}
		}
	}
}

func (d *differ) packages(prev, next *types.LocalNetConfigPlan) {
	before := index(prev.Packages, func(p types.LocalNetConfigPackagePlan) string { return p.Name })
	after := index(next.Packages, func(p types.LocalNetConfigPackagePlan) string { return p.Name })
	for _, p := range prev.Packages {
		if _, ok := after[p.Name]; !ok {
			d.add(ChangeRecreate, childPath("packages", p.Name), p.Name, "", "removes package "+p.Name+", which unvets it")
		}
	}
	for _, p := range next.Packages {
		path := childPath("packages", p.Name)
		old, ok := before[p.Name]
		if !ok {
			d.add(ChangeProvision, path, "", p.Name, "adds package "+p.Name)
			continue
		}
		if old.Path != p.Path {
			d.add(ChangeProvision, path+".path", old.Path, p.Path, "uploads the package from a new path")
		}
		for _, t := range missing(old.UploadTo, p.UploadTo) {
			d.add(ChangeRecreate, path+".uploadTo", t, "", "stops uploading to "+t)
		}
		for _, t := range missing(p.UploadTo, old.UploadTo) {
			d.add(ChangeProvision, path+".uploadTo", "", t, "uploads to "+t)
		}
	}
	common := func(plan *types.LocalNetConfigPlan) []types.LocalNetConfigVetCell {
		var out []types.LocalNetConfigVetCell
		for _, c := range plan.Vetting {
			_, inPrev := before[c.Package]
			_, inNext := after[c.Package]
			if inPrev && inNext {
				out = append(out, c)
			}
		}
		return out
	}
	was, now := common(prev), common(next)
	for _, c := range was {
		if !slices.Contains(now, c) {
			d.add(ChangeRecreate, vetPath(c), c.Node, "", "unvets "+c.Package+" for "+c.Node+" on "+c.Synchronizer)
		}
	}
	for _, c := range now {
		if !slices.Contains(was, c) {
			d.add(ChangeProvision, vetPath(c), "", c.Node, "vets "+c.Package+" for "+c.Node+" on "+c.Synchronizer)
		}
	}
}

func vetPath(c types.LocalNetConfigVetCell) string {
	return childPath(childPath(childPath("packages", c.Package), "vet"), c.Synchronizer)
}
