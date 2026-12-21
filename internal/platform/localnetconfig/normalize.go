package localnetconfig

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
)

func Normalize(f *File) *File {
	out := *f
	out.DedicatedSynchronizers = make(DedicatedSynchronizers, len(f.DedicatedSynchronizers))
	for i, s := range f.DedicatedSynchronizers {
		s.Alias = cmp.Or(s.Alias, s.Name)
		out.DedicatedSynchronizers[i] = s
	}
	if f.SV != nil {
		out.SV = &SVConfig{Synchronizers: normalizeConnections(f.SV.Synchronizers)}
	}
	out.Validators = Validators{List: normalizeValidators(f.Validators)}
	out.Packages = Packages{List: normalizePackages(&out, f.Packages.List), Project: f.Packages.Project, set: f.Packages.set}
	return &out
}

func normalizeValidators(vs Validators) []Validator {
	switch {
	case vs.count:
		list := make([]Validator, max(vs.Count, 0))
		for i := range list {
			list[i] = Validator{Name: "validator-" + strconv.Itoa(i+1)}
		}
		return list
	case vs.List == nil:
		return []Validator{{Name: AppProvider}, {Name: AppUser}}
	}
	list := make([]Validator, len(vs.List))
	for i, v := range vs.List {
		v.Synchronizers = normalizeConnections(v.Synchronizers)
		v.Parties = slices.Clone(v.Parties)
		v.Users = normalizeUsers(v.Users)
		list[i] = v
	}
	return list
}

func normalizeConnections(conns []Connection) []Connection {
	out := make([]Connection, len(conns))
	for i, c := range conns {
		priority := 0
		if c.Priority != nil {
			priority = *c.Priority
		}
		c.Priority = &priority
		out[i] = c
	}
	return out
}

func normalizeUsers(users []User) []User {
	out := make([]User, len(users))
	for i, u := range users {
		u.Rights = slices.Clone(u.Rights)
		parties := make([]UserParty, len(u.Parties))
		for j, p := range u.Parties {
			if p.Rights == nil {
				p.Rights = []PartyRight{PartyRightCanActAs}
			} else {
				p.Rights = slices.Clone(p.Rights)
			}
			parties[j] = p
		}
		u.Parties = parties
		out[i] = u
	}
	return out
}

func normalizePackages(f *File, packages []Package) []Package {
	names := make([]string, len(f.Validators.List))
	joined := map[string][]Connection{}
	for i, v := range f.Validators.List {
		names[i] = v.Name
		joined[v.Name] = v.Synchronizers
	}
	if f.SV != nil {
		joined[SVName] = f.SV.Synchronizers
	}
	syncs := []string{GlobalSynchronizer}
	for _, s := range f.DedicatedSynchronizers {
		syncs = append(syncs, s.Name)
	}
	out := make([]Package, len(packages))
	for i, p := range packages {
		if p.Name == "" && p.DAR != "" {
			p.Name = darStem(p.DAR)
		}
		if p.UploadTo == nil {
			p.UploadTo = names
		}
		p.UploadTo = slices.Clone(p.UploadTo)
		vet := maps.Clone(p.Vet)
		if vet == nil {
			vet = map[string][]string{}
		}
		for _, sync := range syncs {
			if _, set := vet[sync]; set {
				continue
			}
			var members []string
			for _, who := range p.UploadTo {
				if connected(joined[who], sync) {
					members = append(members, who)
				}
			}
			if members != nil {
				vet[sync] = members
			}
		}
		p.Vet = vet
		out[i] = p
	}
	return out
}

func connected(conns []Connection, sync string) bool {
	return sync == GlobalSynchronizer || slices.ContainsFunc(conns, func(c Connection) bool { return c.Name == sync })
}
