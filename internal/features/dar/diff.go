package dar

import (
	"sort"
	"strconv"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile"
)

type Diff struct {
	Left  *DiffSide `json:"left"`
	Right *DiffSide `json:"right"`

	SDKVersionChanged bool `json:"sdk_version_changed"`

	MainNameMatches bool `json:"main_name_matches"`

	MainVersionDelta string `json:"main_version_delta"`

	MainLFMajorChanged bool `json:"main_lf_major_changed"`

	AddedPackages   []*darfile.PackageMeta `json:"added_packages"`
	RemovedPackages []*darfile.PackageMeta `json:"removed_packages"`
	ChangedPackages []PackageChange        `json:"changed_packages"`

	SCUSignals []SCUSignal `json:"scu_signals"`
}

type DiffSide struct {
	Path          string `json:"path"`
	MainName      string `json:"main_name"`
	MainVersion   string `json:"main_version"`
	MainPackageID string `json:"main_package_id"`
	MainLFVersion string `json:"main_lf_version"`
	SdkVersion    string `json:"sdk_version"`
	TotalPackages int    `json:"total_packages"`
}

type PackageChange struct {
	Name             string `json:"name"`
	LeftVersion      string `json:"left_version"`
	RightVersion     string `json:"right_version"`
	LeftPackageID    string `json:"left_package_id"`
	RightPackageID   string `json:"right_package_id"`
	LFVersionChanged bool   `json:"lf_version_changed"`
}

type SCUSignal struct {
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

func Compare(left, right *darfile.Info) *Diff {
	leftMain := left.MainPackage()
	rightMain := right.MainPackage()

	d := &Diff{
		Left:  sideOf(left, leftMain),
		Right: sideOf(right, rightMain),
	}

	if left.Manifest != nil && right.Manifest != nil {
		d.SDKVersionChanged = left.Manifest.SdkVersion != right.Manifest.SdkVersion
	}

	if leftMain != nil && rightMain != nil {
		d.MainNameMatches = leftMain.Name == rightMain.Name
		d.MainVersionDelta = versionDelta(leftMain.Version, rightMain.Version)
		d.MainLFMajorChanged = leftMain.LFMajor != rightMain.LFMajor && leftMain.LFMajor != "" && rightMain.LFMajor != ""
	}

	d.AddedPackages, d.RemovedPackages, d.ChangedPackages = packageDelta(left.Packages, right.Packages)

	d.SCUSignals = computeSCUSignals(d, leftMain, rightMain)
	return d
}

func sideOf(info *darfile.Info, main *darfile.PackageMeta) *DiffSide {
	side := &DiffSide{
		Path:          info.Path,
		MainPackageID: info.MainPackageID,
		TotalPackages: len(info.Packages),
	}
	if info.Manifest != nil {
		side.SdkVersion = info.Manifest.SdkVersion
	}
	if main != nil {
		side.MainName = main.Name
		side.MainVersion = main.Version
		side.MainLFVersion = main.LFVersion()
	}
	return side
}

func versionDelta(a, b string) string {
	if a == "" || b == "" {
		return "incomparable"
	}
	if a == b {
		return "unchanged"
	}
	cmp := compareSemverish(a, b)
	switch {
	case cmp < 0:
		return "bumped"
	case cmp > 0:
		return "downgraded"
	}
	return "unchanged"
}

func compareSemverish(a, b string) int {
	aRel, aPre := splitPreRelease(a)
	bRel, bPre := splitPreRelease(b)

	if c := compareDotted(aRel, bRel); c != 0 {
		return c
	}

	switch {
	case aPre == "" && bPre == "":
		return 0
	case aPre == "":
		return 1
	case bPre == "":
		return -1
	}
	return compareDotted(aPre, bPre)
}

func splitPreRelease(v string) (release, pre string) {
	if plus := strings.IndexByte(v, '+'); plus >= 0 {
		v = v[:plus]
	}
	if dash := strings.IndexByte(v, '-'); dash >= 0 {
		return v[:dash], v[dash+1:]
	}
	return v, ""
}

func compareDotted(a, b string) int {
	aParts := strings.Split(a, ".")
	bParts := strings.Split(b, ".")
	n := len(aParts)
	if len(bParts) > n {
		n = len(bParts)
	}
	for i := 0; i < n; i++ {
		if i >= len(aParts) {
			return -1
		}
		if i >= len(bParts) {
			return 1
		}
		ap, bp := aParts[i], bParts[i]
		an, aNum := atoi(ap)
		bn, bNum := atoi(bp)
		switch {
		case aNum && bNum:
			if an != bn {
				if an < bn {
					return -1
				}
				return 1
			}
		case aNum:
			return -1
		case bNum:
			return 1
		default:
			if ap != bp {
				if ap < bp {
					return -1
				}
				return 1
			}
		}
	}
	return 0
}

func atoi(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

func packageDelta(left, right []*darfile.PackageMeta) (added, removed []*darfile.PackageMeta, changed []PackageChange) {
	leftByName := indexByName(left)
	rightByName := indexByName(right)

	for name, l := range leftByName {
		r, ok := rightByName[name]
		if !ok {
			removed = append(removed, l)
			continue
		}
		if l.PackageID != r.PackageID || l.Version != r.Version {
			changed = append(changed, PackageChange{
				Name:             name,
				LeftVersion:      l.Version,
				RightVersion:     r.Version,
				LeftPackageID:    l.PackageID,
				RightPackageID:   r.PackageID,
				LFVersionChanged: l.LFMajor != r.LFMajor && l.LFMajor != "" && r.LFMajor != "",
			})
		}
	}
	for name, r := range rightByName {
		if _, ok := leftByName[name]; !ok {
			added = append(added, r)
		}
	}

	sort.SliceStable(added, func(i, j int) bool { return added[i].Name < added[j].Name })
	sort.SliceStable(removed, func(i, j int) bool { return removed[i].Name < removed[j].Name })
	sort.SliceStable(changed, func(i, j int) bool { return changed[i].Name < changed[j].Name })
	return
}

func indexByName(pkgs []*darfile.PackageMeta) map[string]*darfile.PackageMeta {
	m := make(map[string]*darfile.PackageMeta, len(pkgs))
	for _, p := range pkgs {
		if p.IsMain {
			continue
		}
		if prev, ok := m[p.Name]; ok && compareSemverish(prev.Version, p.Version) >= 0 {
			continue
		}
		m[p.Name] = p
	}
	return m
}

func computeSCUSignals(d *Diff, leftMain, rightMain *darfile.PackageMeta) []SCUSignal {
	var out []SCUSignal

	if leftMain == nil || rightMain == nil {
		out = append(out, SCUSignal{Severity: "warn", Message: "could not identify main package on one side; SCU comparison skipped"})
		return out
	}

	if !d.MainNameMatches {
		out = append(out, SCUSignal{
			Severity: "block",
			Message:  "main package names differ (" + leftMain.Name + " vs " + rightMain.Name + ") — these DARs are not an SCU upgrade pair",
		})
		return out
	}

	switch d.MainVersionDelta {
	case "downgraded":
		out = append(out, SCUSignal{Severity: "block", Message: "main package version was downgraded (" + leftMain.Version + " → " + rightMain.Version + "); SCU rejects downgrades"})
	case "unchanged":
		if leftMain.PackageID != rightMain.PackageID {
			out = append(out, SCUSignal{Severity: "warn", Message: "main package version unchanged but package ID differs — same source rebuilt, or republished with different contents"})
		}
	case "bumped":
		out = append(out, SCUSignal{Severity: "info", Message: "main package version bumped (" + leftMain.Version + " → " + rightMain.Version + ")"})
	}

	if d.MainLFMajorChanged {
		out = append(out, SCUSignal{
			Severity: "block",
			Message:  "Daml-LF major version changed (" + leftMain.LFVersion() + " → " + rightMain.LFVersion() + ") — cross-LF-major SCU is not supported",
		})
	} else if leftMain.LFVersion() != rightMain.LFVersion() {
		out = append(out, SCUSignal{
			Severity: "info",
			Message:  "Daml-LF minor version changed (" + leftMain.LFVersion() + " → " + rightMain.LFVersion() + ")",
		})
	}

	if len(d.ChangedPackages) > 0 {
		out = append(out, SCUSignal{
			Severity: "info",
			Message:  pluralize(len(d.ChangedPackages), "dependency", "dependencies") + " changed version/id — review the per-package changes for SCU impact",
		})
	}
	if len(d.AddedPackages) > 0 {
		out = append(out, SCUSignal{
			Severity: "info",
			Message:  pluralize(len(d.AddedPackages), "new dependency", "new dependencies") + " added — make sure the ledger has all of them vetted",
		})
	}
	if len(d.RemovedPackages) > 0 {
		out = append(out, SCUSignal{
			Severity: "warn",
			Message:  pluralize(len(d.RemovedPackages), "dependency", "dependencies") + " removed — references to them from older versions will dangle",
		})
	}

	out = append(out, SCUSignal{
		Severity: "info",
		Message:  "Compatibility notes are advisory. Validate with Daml tooling before deployment.",
	})
	return out
}

func pluralize(n int, singular, plural string) string {
	if n == 1 {
		return "1 " + singular
	}
	return strconv.Itoa(n) + " " + plural
}
