package localnetconfig

import (
	"cmp"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

type ValidateEnv struct {
	Dirs        []string
	Provisioned []types.LocalNetConfigPackagePlan
}

var (
	supportedLines       = []string{"0.9", "0.10", "0.11"}
	qualificationTargets = []string{"0.10.2", "0.10.3", "0.10.4", "0.10.6", "0.11.0"}
	qualifiedVersions    = []string{"0.10.2", "0.10.3", "0.10.4", "0.10.6", "0.11.0"}
)

const (
	MaxValidators             = 10
	MaxDedicatedSynchronizers = 4
	maxValidatorName          = 12
	maxPriority               = 1000
	maxDisplayName            = 255
	minBasePort               = 1024
	maxBasePort               = 60000
	ledgerAdminUser           = "ledger-api-user"
	maxAmuletAmount           = 1_000_000_000
)

var (
	releaseTag              = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)
	validatorNamePattern    = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	synchronizerNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,19}$`)
	cantonPartyHint         = regexp.MustCompile(`^[A-Za-z0-9:_ -]{1,185}$`)
	cantonUserID            = regexp.MustCompile("^[a-zA-Z0-9@^$.!`\\-#+'~_|:()]{1,128}$")
	amuletAmount            = regexp.MustCompile(`^\d+(\.\d{1,10})?$`)
	hostLabel               = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	maxAmulets              = big.NewRat(maxAmuletAmount, 1)
	reservedSynchronizers   = []string{GlobalSynchronizer, "app"}
	spliceCantonNodes       = []string{"sequencer", "mediator", appSequencer, appMediator}
	cantonConsoleNames      = []string{"participants", "sequencers", "mediators", "nodes"}
)

type validation struct {
	collector
	f        *File
	env      ValidateEnv
	declared map[string]bool
	nodes    map[string]string
	names    []string
	joined   map[string]map[string]bool
}

func Validate(f *File, env ValidateEnv) []Issue {
	v := &validation{
		collector: collector{positions: f.positions},
		f:         f,
		env:       env,
		declared:  map[string]bool{},
		nodes:     map[string]string{},
		joined:    map[string]map[string]bool{},
	}
	v.spliceVersion()
	v.instanceName()
	v.basePort()
	v.auth()
	v.remote()
	v.dedicatedSynchronizers()
	v.validators()
	v.sv()
	v.appSynchronizer()
	v.unusedSynchronizers()
	v.packages()
	return v.sorted()
}

func (v *validation) spliceVersion() {
	tag := v.f.SpliceVersion
	if tag == "" {
		if _, ok := DefaultSpliceVersion(); !ok {
			v.errorf("spliceVersion", CodeRequired, "set spliceVersion: no Splice release has passed the acceptance run yet, so there is no default (targets: %s)", strings.Join(qualificationTargets, ", "))
		}
		return
	}
	m := releaseTag.FindStringSubmatch(tag)
	if m == nil {
		defaultVersion, _ := DefaultSpliceVersion()
		v.errorf("spliceVersion", CodeInvalid, "%q is not a Splice release; use MAJOR.MINOR.PATCH, for example %s", tag, cmp.Or(defaultVersion, qualificationTargets[len(qualificationTargets)-1]))
		return
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if !slices.Contains(supportedLines, strconv.Itoa(major)+"."+strconv.Itoa(minor)) {
		v.errorf("spliceVersion", CodeUnsupported, "%s cannot be used with LocalNet config files (supported: Splice %s; qualification targets: %s)",
			tag, listed(supportedLines), strings.Join(qualificationTargets, ", "))
		return
	}
	switch {
	case slices.Contains(qualifiedVersions, tag):
	case slices.Contains(qualificationTargets, tag):
		v.warnf("spliceVersion", CodeUnqualified, "%s has not passed the acceptance run yet (qualified: %s)", tag, qualifiedList())
	default:
		v.warnf("spliceVersion", CodeUnqualified, "%s is selectable but not a qualification target (targets: %s; qualified: %s)", tag, strings.Join(qualificationTargets, ", "), qualifiedList())
	}
}

func listed(items []string) string {
	last := len(items) - 1
	return strings.Join(items[:last], ", ") + " and " + items[last]
}

func qualifiedList() string {
	if len(qualifiedVersions) == 0 {
		return "none yet"
	}
	return strings.Join(qualifiedVersions, ", ")
}

func (v *validation) instanceName() {
	if v.f.Name != "" && registry.ValidateName(v.f.Name) != nil {
		v.errorf("name", CodeInvalid, "%q is not a valid instance name (1-63 lowercase letters, digits or hyphens, starting and ending with a letter or digit)", v.f.Name)
	}
}

func (v *validation) basePort() {
	if p := v.f.BasePort; p != 0 && (p < minBasePort || p > maxBasePort) {
		v.errorf("basePort", CodeInvalid, "must be between %d and %d", minBasePort, maxBasePort)
	}
}

func (v *validation) auth() {
	a := v.f.Auth
	if a == nil {
		return
	}
	switch a.Mode {
	case "", AuthUnsafeHS256:
	case "oauth2":
		v.errorf("auth.mode", CodeUnsupported, `"oauth2" is not available yet; LocalNet uses HS256 with the secret "unsafe"`)
	default:
		v.errorf("auth.mode", CodeInvalid, "unknown mode %q (supported: %s)", a.Mode, AuthUnsafeHS256)
	}
	if a.Keycloak != nil {
		v.warnf("auth.keycloak", CodeIgnored, "ignored, because DevKit runs Splice LocalNet's HS256 auth")
	}
}

func (v *validation) remote() {
	r := v.f.Remote
	if r == nil {
		return
	}
	if r.Host != "" && !validHost(r.Host) {
		v.errorf("remote.host", CodeInvalid, "%q is not a hostname or IP address", r.Host)
	}
	if r.User != "" && strings.ContainsAny(r.User, " \t@:/") {
		v.errorf("remote.user", CodeInvalid, "%q is not a valid SSH user name", r.User)
	}
	if r.Port != 0 && (r.Port < 1 || r.Port > 65535) {
		v.errorf("remote.port", CodeInvalid, "must be between 1 and 65535")
	}
}

func validHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	if len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if !hostLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func (v *validation) dedicatedSynchronizers() {
	syncs := v.f.DedicatedSynchronizers
	if len(syncs) > MaxDedicatedSynchronizers {
		v.errorf("dedicatedSynchronizers", CodeLimit, "at most %d dedicated synchronizers are supported (got %d)", MaxDedicatedSynchronizers, len(syncs))
	}
	aliases := map[string]string{}
	for _, s := range syncs {
		p := childPath("dedicatedSynchronizers", s.Name)
		v.declared[s.Name] = true
		switch {
		case slices.Contains(reservedSynchronizers, s.Name):
			v.errorf(p, CodeReserved, "reserved name")
		case !synchronizerNamePattern.MatchString(s.Name):
			v.errorf(p, CodeInvalid, `synchronizer names start with a lowercase letter and use only lowercase letters, digits and hyphens, at most 20 characters (Canton limits "<name>-sequencer" to 30)`)
		}
		alias := s.Name
		if s.Alias != "" {
			alias = s.Alias
			ap := p + ".alias"
			switch {
			case s.Name == AppSynchronizer && s.Alias != AppSynchronizer:
				v.errorf(ap, CodeReserved, "the upstream app-synchronizer keeps its alias")
			case slices.Contains(reservedSynchronizers, s.Alias):
				v.errorf(ap, CodeReserved, "reserved name")
			case !synchronizerNamePattern.MatchString(s.Alias):
				v.errorf(ap, CodeInvalid, "aliases follow the same rule as synchronizer names")
			}
		}
		if other, dup := aliases[alias]; dup {
			v.errorf(p, CodeDuplicate, "duplicate synchronizer alias %q (also used by %s)", alias, other)
		}
		aliases[alias] = s.Name
		v.nodes[sequencerNode(alias)] = s.Name
		v.nodes[mediatorNode(alias)] = s.Name
	}
}

func (v *validation) declaredList() string {
	if len(v.f.DedicatedSynchronizers) == 0 {
		return "no dedicatedSynchronizers are declared"
	}
	names := make([]string, 0, len(v.f.DedicatedSynchronizers))
	for _, s := range v.f.DedicatedSynchronizers {
		names = append(names, s.Name)
	}
	return "declared: " + strings.Join(names, ", ")
}

func (v *validation) validators() {
	vs := v.f.Validators
	switch {
	case vs.count && vs.Count < 1:
		v.errorf("validators", CodeInvalid, "must be at least 1")
		return
	case vs.count && vs.Count > MaxValidators, !vs.count && len(vs.List) > MaxValidators:
		v.errorf("validators", CodeLimit, "at most %d validators are supported (got %d)", MaxValidators, max(vs.Count, len(vs.List)))
		return
	case !vs.count && vs.List != nil && len(vs.List) == 0:
		v.errorf("validators", CodeInvalid, "must not be empty")
		return
	}
	for _, val := range Normalize(v.f).Validators.List {
		v.names = append(v.names, val.Name)
	}
	seen := map[string]int{}
	for i, val := range vs.List {
		p := itemPath("validators", i)
		v.validatorName(p+".name", val.Name)
		if prev, dup := seen[val.Name]; dup && val.Name != "" {
			v.errorf(p+".name", CodeDuplicate, "duplicate validator name %q (same as validators[%d])", val.Name, prev)
		}
		seen[val.Name] = i
		v.joined[val.Name] = v.connections(p+".synchronizers", val.Synchronizers)
		v.parties(p+".parties", val.Parties)
		v.users(p+".users", val.Name, val.Users)
		v.fundingUsers(p+".parties", val)
	}
	for _, name := range v.names {
		if v.joined[name] == nil {
			v.joined[name] = map[string]bool{GlobalSynchronizer: true}
		}
	}
}

func (v *validation) validatorName(path, name string) {
	lower := strings.ToLower(name)
	switch {
	case name == "":
	case lower == SVName:
		v.errorf(path, CodeReserved, `"sv" is reserved for the Super Validator`)
	case name != lower:
		v.errorf(path, CodeInvalid, "%q must be lowercase; use %q", name, lower)
	case slices.Contains(spliceCantonNodes, name):
		v.errorf(path, CodeReserved, "%q is reserved for a Canton node that Splice LocalNet runs", name)
	case slices.Contains(cantonConsoleNames, name):
		v.errorf(path, CodeReserved, "%q is reserved for the Canton console", name)
	case v.nodes[name] != "":
		v.errorf(path, CodeReserved, "%q is the name of a Canton node that synchronizer %q runs", name, v.nodes[name])
	case !validatorNamePattern.MatchString(name):
		v.errorf(path, CodeInvalid, "validator names start with a letter and use only lowercase letters, digits and hyphens")
	case len(name) > maxValidatorName:
		v.errorf(path, CodeInvalid, `%q has %d characters; validator names have at most %d, because Splice names the backend "<name>-validator_backend" and Canton limits node names to 30`, name, len(name), maxValidatorName)
	}
}

func (v *validation) connections(path string, conns []Connection) map[string]bool {
	joined := map[string]bool{GlobalSynchronizer: true}
	for j, c := range conns {
		p := itemPath(path, j)
		switch {
		case c.Name == "":
		case c.Name == GlobalSynchronizer:
			v.errorf(p+".name", CodeInvalid, "every participant is always connected to the Global synchronizer; list only dedicated synchronizers")
		case !v.declared[c.Name]:
			v.errorf(p+".name", CodeUnknownReference, "unknown synchronizer %q (%s)", c.Name, v.declaredList())
		case joined[c.Name]:
			v.errorf(p+".name", CodeDuplicate, "%q is listed twice", c.Name)
		default:
			joined[c.Name] = true
		}
		if c.Priority != nil && (*c.Priority < 0 || *c.Priority > maxPriority) {
			v.errorf(p+".priority", CodeInvalid, "must be between 0 and %d", maxPriority)
		}
	}
	return joined
}

func (v *validation) parties(path string, parties []Party) {
	seen := map[string]int{}
	for k, party := range parties {
		p := itemPath(path, k)
		v.partyHint(p+".hint", party.Hint)
		if prev, dup := seen[party.Hint]; dup && party.Hint != "" {
			v.errorf(p+".hint", CodeDuplicate, "duplicate party hint %q (same as parties[%d])", party.Hint, prev)
		}
		seen[party.Hint] = k
		if party.DisplayName != "" {
			v.warnf(p+".displayName", CodeIgnored, "ignored, because Ledger API party allocation takes no display name")
		}
		if len(party.DisplayName) > maxDisplayName {
			v.errorf(p+".displayName", CodeInvalid, "must be at most %d characters", maxDisplayName)
		}
		if party.Amulets != "" {
			v.amulets(p+".amulets", party.Amulets)
		}
	}
}

func (v *validation) partyHint(path, hint string) {
	switch {
	case hint == "":
	case strings.Contains(hint, "::"):
		v.errorf(path, CodeInvalid, `%q contains "::", which Canton reserves to separate the hint from the namespace`, hint)
	case strings.HasSuffix(hint, ":"):
		v.errorf(path, CodeInvalid, `%q ends in ":", so the party id "<hint>::<namespace>" would not read back as this hint`, hint)
	case !cantonPartyHint.MatchString(hint):
		v.errorf(path, CodeInvalid, "%q is not a Canton party hint: 1 to 185 letters, digits, spaces, colons, hyphens or underscores", hint)
	}
}

func (v *validation) amulets(path string, amount Decimal) {
	r, ok := new(big.Rat).SetString(string(amount))
	switch {
	case !amuletAmount.MatchString(string(amount)) || !ok || r.Sign() <= 0:
		v.errorf(path, CodeInvalid, "must be a positive Amulet amount with at most 10 decimals")
	case r.Cmp(maxAmulets) > 0:
		v.errorf(path, CodeLimit, "must be at most %s", maxAmulets.FloatString(0))
	}
}

func (v *validation) fundingUsers(path string, val Validator) {
	for k, party := range val.Parties {
		if party.Amulets == "" || party.Hint == "" || slices.ContainsFunc(val.Users, func(u User) bool { return u.PrimaryParty == party.Hint }) {
			continue
		}
		p := itemPath(path, k) + ".amulets"
		switch {
		case party.Hint == ledgerAdminUser || party.Hint == val.Name || !cantonUserID.MatchString(party.Hint):
			v.errorf(p, CodeInvalid, "funding %q needs a wallet user, and %q cannot be one; declare a user with primaryParty: %s", party.Hint, party.Hint, party.Hint)
		case slices.ContainsFunc(val.Users, func(u User) bool { return u.ID == party.Hint }):
			v.errorf(p, CodeDuplicate, "funding %q onboards a wallet user named %q, which the users list already declares with another primary party; set its primaryParty to %s", party.Hint, party.Hint, party.Hint)
		}
	}
}

func (v *validation) users(path, validator string, users []User) {
	seen := map[string]int{}
	for j, u := range users {
		p := itemPath(path, j)
		switch {
		case u.ID == "":
		case u.ID == ledgerAdminUser:
			v.errorf(p+".id", CodeReserved, "%q is reserved for the participant's admin user", u.ID)
		case u.ID == validator:
			v.errorf(p+".id", CodeReserved, "%q is reserved for the validator's wallet admin user", u.ID)
		case !cantonUserID.MatchString(u.ID):
			v.errorf(p+".id", CodeInvalid, "%q is not a Canton user id: 1 to 128 letters, digits or @^$.!`-#+'~_|:()", u.ID)
		}
		if prev, dup := seen[u.ID]; dup && u.ID != "" {
			v.errorf(p+".id", CodeDuplicate, "duplicate user id %q (same as users[%d])", u.ID, prev)
		}
		seen[u.ID] = j
		v.partyHint(p+".primaryParty", u.PrimaryParty)
		for k, r := range u.Rights {
			switch {
			case !slices.Contains(Rights, r):
				v.errorf(itemPath(p+".rights", k), CodeInvalid, "unknown right %q (expected one of: %s)", r, joinStrings(Rights))
			case u.PrimaryParty == "" && slices.Contains(PartyRights, PartyRight(r)):
				v.errorf(itemPath(p+".rights", k), CodeInvalid, "%s applies to the primary party, so set primaryParty or list the party under parties", r)
			}
		}
		for k, up := range u.Parties {
			pp := itemPath(p+".parties", k)
			v.partyHint(pp+".hint", up.Hint)
			for l, r := range up.Rights {
				if !slices.Contains(PartyRights, r) {
					v.errorf(itemPath(pp+".rights", l), CodeInvalid, "unknown right %q (expected one of: %s)", r, joinStrings(PartyRights))
				}
			}
		}
	}
}

func joinStrings[S ~string](items []S) string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = string(s)
	}
	return strings.Join(out, ", ")
}

func (v *validation) sv() {
	var conns []Connection
	if v.f.SV != nil {
		conns = v.f.SV.Synchronizers
	}
	v.joined[SVName] = v.connections("sv.synchronizers", conns)
}

func (v *validation) appSynchronizer() {
	if v.declared[AppSynchronizer] && len(v.names) > 0 && !slices.Contains(v.names, AppProvider) {
		v.errorf(childPath("dedicatedSynchronizers", AppSynchronizer), CodeUnknownReference,
			`needs validator "app-provider" (its sequencer and mediator live in the app-provider config)`)
	}
}

func (v *validation) unusedSynchronizers() {
	for _, s := range v.f.DedicatedSynchronizers {
		used := false
		for _, joined := range v.joined {
			used = used || joined[s.Name]
		}
		if !used {
			v.warnf(childPath("dedicatedSynchronizers", s.Name), CodeUnused, "no validator connects to it")
		}
	}
}

func (v *validation) packages() {
	names := map[string]int{}
	if v.f.Packages.Project {
		v.errorf("packages", CodeNotFound, "%q uses the Daml project DevKit runs from, and there is none: run DevKit from a directory with %s or %s, through dpm, or list the project under packages", PackagesFromProject, damlProjectFile, multiPackageFile)
	}
	for i, pkg := range v.f.Packages.List {
		p := itemPath("packages", i)
		switch {
		case (pkg.DAR == "") == (pkg.Project == ""):
			v.errorf(p, CodeInvalid, "set exactly one of dar, project")
		case pkg.DAR != "":
			v.darFile(p+".dar", pkg.DAR)
		default:
			v.projectDir(p+".project", pkg.Project)
		}
		name, namePath := packageName(pkg, v.env.Dirs), p+".name"
		switch {
		case pkg.Name != "":
		case pkg.DAR != "":
			namePath = p + ".dar"
		default:
			namePath = p + ".project"
		}
		if prev, dup := names[name]; dup && name != "" {
			v.errorf(namePath, CodeDuplicate, "package name %q is already used by packages[%d]; set a different name", name, prev)
		}
		names[name] = i
		v.vet(p+".vet", pkg.Vet, v.uploadTargets(p+".uploadTo", pkg.UploadTo))
	}
}

func packageName(pkg Package, dirs []string) string {
	switch {
	case pkg.Name != "":
		return pkg.Name
	case pkg.DAR != "":
		return darStem(pkg.DAR)
	case pkg.Project != "" && !canLocate(dirs, pkg.Project):
		return filepath.Clean(pkg.Project)
	case pkg.Project != "":
		return projectName(resolvePath(dirs, pkg.Project))
	}
	return ""
}

func darStem(path string) string {
	return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
}

func (v *validation) uploadTargets(path string, targets []string) []string {
	if targets == nil {
		return v.names
	}
	if len(targets) == 0 {
		v.errorf(path, CodeInvalid, "must not be empty; omit uploadTo to upload to every validator")
		return nil
	}
	var out []string
	for j, t := range targets {
		p := itemPath(path, j)
		switch {
		case slices.Contains(targets[:j], t):
			v.errorf(p, CodeDuplicate, "%q is listed twice", t)
		case t != SVName && !slices.Contains(v.names, t):
			v.errorf(p, CodeUnknownReference, "unknown upload target %q (expected sv or a validator: %s)", t, strings.Join(v.names, ", "))
		default:
			out = append(out, t)
		}
	}
	return out
}

func (v *validation) vet(path string, vet map[string][]string, targets []string) {
	keys := make([]string, 0, len(vet))
	for k := range vet {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, sync := range keys {
		p := childPath(path, sync)
		if sync != GlobalSynchronizer && !v.declared[sync] {
			v.errorf(p, CodeUnknownReference, "unknown synchronizer %q (global or %s)", sync, v.declaredList())
			continue
		}
		for k, who := range vet[sync] {
			wp := itemPath(p, k)
			switch {
			case slices.Contains(vet[sync][:k], who):
				v.errorf(wp, CodeDuplicate, "%q is listed twice", who)
			case !slices.Contains(targets, who):
				v.errorf(wp, CodeUnknownReference, "%q is not an upload target of this package (uploadTo: %s)", who, strings.Join(targets, ", "))
			case !v.joined[who][sync]:
				v.errorf(wp, CodeUnknownReference, "%q is not connected to %s", who, sync)
			}
		}
	}
}

func (v *validation) locateFile(rel string) (string, os.FileInfo, bool) {
	for _, c := range candidatePaths(v.env.Dirs, rel) {
		if info, err := os.Stat(c); err == nil {
			return c, info, true
		}
	}
	return "", nil, false
}

func canLocate(dirs []string, path string) bool {
	return len(dirs) > 0 || filepath.IsAbs(path)
}

func (v *validation) lookedIn(path string) string {
	if filepath.IsAbs(path) {
		return ""
	}
	return " (looked in " + strings.Join(v.env.Dirs, ", ") + ")"
}

func (v *validation) darFile(path, rel string) {
	if !canLocate(v.env.Dirs, rel) {
		return
	}
	_, info, ok := v.locateFile(rel)
	switch {
	case !ok && v.provisioned(PackageSourceDAR, rel):
	case !ok:
		v.errorf(path, CodeNotFound, "%s not found%s", rel, v.lookedIn(rel))
	case info.IsDir():
		v.errorf(path, CodeInvalid, "%s is a directory; use project for a Daml project", rel)
	}
}

func (v *validation) projectDir(path, rel string) {
	if !canLocate(v.env.Dirs, rel) {
		return
	}
	dir, info, ok := v.locateFile(rel)
	if !ok && v.provisioned(PackageSourceDaml, rel) {
		return
	}
	if !ok || !info.IsDir() {
		v.errorf(path, CodeNotFound, "project directory %s not found%s", rel, v.lookedIn(rel))
		return
	}
	for _, marker := range []string{"daml.yaml", "multi-package.yaml"} {
		if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
			return
		}
	}
	if !v.provisioned(PackageSourceDaml, rel) {
		v.errorf(path, CodeNotFound, "no daml.yaml or multi-package.yaml in %s", dir)
	}
}

func (v *validation) provisioned(source, rel string) bool {
	_, ok := provisionedAt(v.env.Provisioned, v.env.Dirs, source, rel)
	return ok
}
