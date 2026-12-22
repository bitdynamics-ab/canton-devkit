package dar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin"
	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const maxInspectBytes = 4 << 20

const inspectRequestTimeout = 15 * time.Second

const vettingPostMax = 64 << 10

func handleDARInspect(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}
	mainID := r.PathValue("id")
	if !isLowerHexPackageID(mainID) {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest,
			"invalid package id",
			"package id must be 64 hex chars")
		return
	}
	role, ok := resolveRoleParam(w, r)
	if !ok {
		return
	}

	state, err := registry.Read(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			httpjson.WriteErrorWithCode(w, http.StatusNotFound,
				httpjson.ErrCodeNotFound,
				"instance "+name+" not registered")
			return
		}
		httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
		return
	}
	cfg, ok := requireParticipantAccess(w, state, name, role)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), inspectRequestTimeout)
	defer cancel()

	client, err := admin.Connect(ctx, cfg)
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "dial canton admin", err)
		return
	}
	defer func() { _ = client.Close() }()

	resp, err := client.Package.GetDar(ctx, &adminproto.GetDarRequest{
		MainPackageId: mainID,
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not_found") ||
			strings.Contains(strings.ToLower(err.Error()), "notfound") {
			httpjson.WriteErrorWithCode(w, http.StatusNotFound,
				httpjson.ErrCodeNotFound,
				"no DAR with main package id "+mainID+" on participant "+role)
			return
		}
		httpjson.WriteError(w, http.StatusBadGateway, "fetch dar", err)
		return
	}
	payload := resp.GetPayload()
	if len(payload) == 0 {
		httpjson.WriteError(w, http.StatusBadGateway, "empty DAR payload from participant", nil)
		return
	}

	tree, err := buildInspectTree(payload)
	if err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "parse DAR", err)
		return
	}
	tree["schema_version"] = types.SchemaVersion
	tree["instance"] = name
	tree["role"] = role

	body, err := json.MarshalIndent(tree, "", "  ")
	if err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "marshal inspect", err)
		return
	}
	if len(body) > maxInspectBytes {
		httpjson.WriteErrorWithCode(w, http.StatusRequestEntityTooLarge,
			httpjson.ErrCodeRequestTooLarge,
			fmt.Sprintf("inspect payload %d bytes exceeds %d cap",
				len(body), maxInspectBytes),
			"DAR has too many modules/templates to inspect via the Web UI; use `dpm localnet dar info` from the CLI")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func buildInspectTree(payload []byte) (map[string]any, error) {
	info, err := darfile.OpenBytes(payload)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"main":     info.MainPackageID,
		"sha256":   info.SHA256,
		"packages": []map[string]any{},
	}
	if main := info.MainPackage(); main != nil {
		out["name"] = main.Name
		out["version"] = main.Version
	}
	pkgs := make([]map[string]any, 0, len(info.Packages))
	for _, p := range info.Packages {
		pkg := map[string]any{
			"package_id": p.PackageID,
			"name":       p.Name,
			"version":    p.Version,
			"lf_version": p.LFVersion(),
			"size_bytes": p.SizeBytes,
			"is_main":    p.IsMain,
		}
		if p.Contents != nil {
			pkg["contents"] = p.Contents
		}
		pkgs = append(pkgs, pkg)
	}
	out["packages"] = pkgs
	return out, nil
}

func isLowerHexPackageID(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func resolveRoleParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	role := r.URL.Query().Get("role")
	if role == "" {
		role = "app-provider"
	}
	if !darops.IsRole(role) {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest,
			"invalid role: "+role,
			"role must be one of app-user, app-provider, sv")
		return "", false
	}
	return role, true
}

func requireParticipantAccess(w http.ResponseWriter, state *registry.State, name, role string) (admin.Config, bool) {
	cfg, err := darops.ResolveParticipant(state, role, "", true)
	if err == nil {
		return cfg, true
	}
	var portErr *darops.ErrPortNotRecorded
	if errors.As(err, &portErr) {
		httpjson.WriteErrorWithCode(w, http.StatusServiceUnavailable,
			"PARTICIPANT_PORT_NOT_RECORDED",
			"instance "+name+" was started before participant ports were recorded",
			"restart the instance with `dpm localnet down "+name+
				"` followed by `dpm localnet up "+name+
				"` — the new up flow captures all Canton API ports")
		return admin.Config{}, false
	}
	var credErr *darops.ErrNoCredential
	if errors.As(err, &credErr) {
		httpjson.WriteError(w, http.StatusInternalServerError,
			"no JWT recorded for role "+role, credErr)
		return admin.Config{}, false
	}
	httpjson.WriteErrorWithCode(w, http.StatusBadRequest, httpjson.ErrCodeInvalidRequest, err.Error())
	return admin.Config{}, false
}

func handleDARDiff(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}
	a := r.URL.Query().Get("a")
	b := r.URL.Query().Get("b")
	if !isLowerHexPackageID(a) || !isLowerHexPackageID(b) {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest,
			"a and b must each be a 64-hex package id")
		return
	}
	if a == b {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest,
			"a and b refer to the same package id; diff is trivially empty")
		return
	}
	role, ok := resolveRoleParam(w, r)
	if !ok {
		return
	}
	state, err := registry.Read(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			httpjson.WriteErrorWithCode(w, http.StatusNotFound, httpjson.ErrCodeNotFound,
				"instance "+name+" not registered")
			return
		}
		httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
		return
	}
	cfg, ok := requireParticipantAccess(w, state, name, role)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), inspectRequestTimeout)
	defer cancel()

	client, err := admin.Connect(ctx, cfg)
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "dial canton admin", err)
		return
	}
	defer func() { _ = client.Close() }()

	fetch := func(id string) (*darfile.Info, error) {
		resp, err := client.Package.GetDar(ctx, &adminproto.GetDarRequest{MainPackageId: id})
		if err != nil {
			return nil, err
		}
		return darfile.OpenBytes(resp.GetPayload())
	}
	infoA, err := fetch(a)
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "fetch dar a", err)
		return
	}
	infoB, err := fetch(b)
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "fetch dar b", err)
		return
	}

	diff := structuralDiff(infoA, infoB)
	diff["schema_version"] = types.SchemaVersion
	diff["instance"] = name
	diff["role"] = role
	httpjson.WriteJSON(w, http.StatusOK, diff)
}

func structuralDiff(a, b *darfile.Info) map[string]any {
	type tplKey struct{ Module, Name string }
	type ifKey struct{ Module, Name string }

	gather := func(info *darfile.Info) (
		modules map[string]struct{},
		templates map[tplKey][]string,
		interfaces map[ifKey]struct {
			choices, methods []string
		},
	) {
		modules = map[string]struct{}{}
		templates = map[tplKey][]string{}
		interfaces = map[ifKey]struct{ choices, methods []string }{}
		for _, pkg := range info.Packages {
			if pkg.Contents == nil {
				continue
			}
			for _, mod := range pkg.Contents.Modules {
				modules[mod.Name] = struct{}{}
				for _, t := range mod.Templates {
					key := tplKey{Module: mod.Name, Name: t.Name}
					existing := templates[key]
					templates[key] = mergeSorted(existing, t.Choices)
				}
				for _, i := range mod.Interfaces {
					key := ifKey{Module: mod.Name, Name: i.Name}
					cur := interfaces[key]
					cur.choices = mergeSorted(cur.choices, i.Choices)
					cur.methods = mergeSorted(cur.methods, i.Methods)
					interfaces[key] = cur
				}
			}
		}
		return
	}

	modsA, tplA, ifA := gather(a)
	modsB, tplB, ifB := gather(b)

	out := map[string]any{}

	if mainA := a.MainPackage(); mainA != nil {
		out["a"] = map[string]any{
			"main":    a.MainPackageID,
			"name":    mainA.Name,
			"version": mainA.Version,
		}
	}
	if mainB := b.MainPackage(); mainB != nil {
		out["b"] = map[string]any{
			"main":    b.MainPackageID,
			"name":    mainB.Name,
			"version": mainB.Version,
		}
	}

	out["modules_added"] = sortedSetDiff(modsB, modsA)
	out["modules_removed"] = sortedSetDiff(modsA, modsB)

	var tplAdded, tplRemoved []map[string]any
	var tplChanged []map[string]any
	allTplKeys := map[tplKey]struct{}{}
	for k := range tplA {
		allTplKeys[k] = struct{}{}
	}
	for k := range tplB {
		allTplKeys[k] = struct{}{}
	}
	tplKeys := make([]tplKey, 0, len(allTplKeys))
	for k := range allTplKeys {
		tplKeys = append(tplKeys, k)
	}
	sort.Slice(tplKeys, func(i, j int) bool {
		if tplKeys[i].Module != tplKeys[j].Module {
			return tplKeys[i].Module < tplKeys[j].Module
		}
		return tplKeys[i].Name < tplKeys[j].Name
	})
	for _, k := range tplKeys {
		cA, inA := tplA[k]
		cB, inB := tplB[k]
		switch {
		case !inA && inB:
			tplAdded = append(tplAdded, map[string]any{
				"module": k.Module, "name": k.Name, "choices": cB,
			})
		case inA && !inB:
			tplRemoved = append(tplRemoved, map[string]any{
				"module": k.Module, "name": k.Name, "choices": cA,
			})
		case inA && inB:
			added := sortedSliceDiff(cB, cA)
			removed := sortedSliceDiff(cA, cB)
			if len(added) > 0 || len(removed) > 0 {
				tplChanged = append(tplChanged, map[string]any{
					"module":          k.Module,
					"name":            k.Name,
					"choices_added":   added,
					"choices_removed": removed,
				})
			}
		}
	}
	out["templates_added"] = nonNil(tplAdded)
	out["templates_removed"] = nonNil(tplRemoved)
	out["templates_changed"] = nonNil(tplChanged)

	var ifAdded, ifRemoved, ifChanged []map[string]any
	allIfKeys := map[ifKey]struct{}{}
	for k := range ifA {
		allIfKeys[k] = struct{}{}
	}
	for k := range ifB {
		allIfKeys[k] = struct{}{}
	}
	ifKeys := make([]ifKey, 0, len(allIfKeys))
	for k := range allIfKeys {
		ifKeys = append(ifKeys, k)
	}
	sort.Slice(ifKeys, func(i, j int) bool {
		if ifKeys[i].Module != ifKeys[j].Module {
			return ifKeys[i].Module < ifKeys[j].Module
		}
		return ifKeys[i].Name < ifKeys[j].Name
	})
	for _, k := range ifKeys {
		cA, inA := ifA[k]
		cB, inB := ifB[k]
		switch {
		case !inA && inB:
			ifAdded = append(ifAdded, map[string]any{
				"module": k.Module, "name": k.Name,
				"choices": cB.choices, "methods": cB.methods,
			})
		case inA && !inB:
			ifRemoved = append(ifRemoved, map[string]any{
				"module": k.Module, "name": k.Name,
				"choices": cA.choices, "methods": cA.methods,
			})
		case inA && inB:
			cAdded := sortedSliceDiff(cB.choices, cA.choices)
			cRemoved := sortedSliceDiff(cA.choices, cB.choices)
			mAdded := sortedSliceDiff(cB.methods, cA.methods)
			mRemoved := sortedSliceDiff(cA.methods, cB.methods)
			if len(cAdded)+len(cRemoved)+len(mAdded)+len(mRemoved) > 0 {
				ifChanged = append(ifChanged, map[string]any{
					"module":          k.Module,
					"name":            k.Name,
					"choices_added":   cAdded,
					"choices_removed": cRemoved,
					"methods_added":   mAdded,
					"methods_removed": mRemoved,
				})
			}
		}
	}
	out["interfaces_added"] = nonNil(ifAdded)
	out["interfaces_removed"] = nonNil(ifRemoved)
	out["interfaces_changed"] = nonNil(ifChanged)

	return out
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func mergeSorted(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	for _, s := range a {
		seen[s] = struct{}{}
	}
	for _, s := range b {
		seen[s] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func sortedSliceDiff(a, b []string) []string {
	bSet := make(map[string]struct{}, len(b))
	for _, s := range b {
		bSet[s] = struct{}{}
	}
	out := make([]string, 0, len(a))
	for _, s := range a {
		if _, ok := bSet[s]; !ok {
			out = append(out, s)
		}
	}
	return out
}

func sortedSetDiff(a, b map[string]struct{}) []string {
	out := make([]string, 0, len(a))
	for k := range a {
		if _, ok := b[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func handleDARVettingList(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}
	mainID := r.PathValue("id")
	if !isLowerHexPackageID(mainID) {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest, "invalid package id")
		return
	}
	state, err := registry.Read(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			httpjson.WriteErrorWithCode(w, http.StatusNotFound, httpjson.ErrCodeNotFound,
				"instance "+name+" not registered")
			return
		}
		httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), inspectRequestTimeout)
	defer cancel()

	rows := darops.ListVetting(ctx, darops.DialAdmin, state, mainID)

	httpjson.WriteJSON(w, http.StatusOK, types.DARVettingResponse{
		SchemaVersion: types.SchemaVersion,
		Instance:      name,
		Main:          mainID,
		Participants:  rows,
	})
}

type vettingToggleBody struct {
	Vetted bool `json:"vetted"`
}

func handleDARVettingToggle(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return
	}
	mainID := r.PathValue("id")
	if !isLowerHexPackageID(mainID) {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest, "invalid package id")
		return
	}
	role := r.PathValue("role")
	if !darops.IsRole(role) {
		httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
			httpjson.ErrCodeInvalidRequest,
			"invalid role: "+role,
			"role must be one of app-user, app-provider, sv")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, vettingPostMax)
	var body vettingToggleBody
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "decode body", err)
		return
	}

	releaseLock, err := registry.Lock(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotFound) {
			httpjson.WriteErrorWithCode(w, http.StatusNotFound, httpjson.ErrCodeNotFound,
				"instance "+name+" not registered")
			return
		}
		httpjson.WriteError(w, http.StatusInternalServerError, "lock state", err)
		return
	}
	defer releaseLock()

	state, err := registry.Read(name)
	if err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "read state", err)
		return
	}
	cfg, ok := requireParticipantAccess(w, state, name, role)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), inspectRequestTimeout)
	defer cancel()

	client, err := admin.Connect(ctx, cfg)
	if err != nil {
		httpjson.WriteError(w, http.StatusBadGateway, "dial canton admin", err)
		return
	}
	defer func() { _ = client.Close() }()

	if body.Vetted {
		_, err = client.Package.VetDar(ctx, &adminproto.VetDarRequest{
			MainPackageId: mainID,
			Synchronize:   true,
		})
	} else {
		_, err = client.Package.UnvetDar(ctx, &adminproto.UnvetDarRequest{
			MainPackageId: mainID,
		})
	}
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "unimplemented") ||
			strings.Contains(lower, "not supported") {
			httpjson.WriteErrorWithCode(w, http.StatusPreconditionFailed,
				"VETTING_UNSUPPORTED",
				"vetting toggle not supported on this Splice/Canton version",
				"upgrade the participant or vet via `daml ledger upload-dar` from the CLI")
			return
		}
		httpjson.WriteError(w, http.StatusBadGateway, "vet/unvet dar", err)
		return
	}

	httpjson.WriteJSON(w, http.StatusOK, types.DARVettingToggleResponse{
		SchemaVersion: types.SchemaVersion,
		Instance:      name,
		Main:          mainID,
		Role:          role,
		Vetted:        body.Vetted,
	})
}
