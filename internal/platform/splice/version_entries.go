package splice

import (
	"sort"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func CatalogueRows() []VersionStatus {
	rows := make([]VersionStatus, 0, len(SupportedVersions))
	for tag, v := range SupportedVersions {
		rows = append(rows, VersionStatus{
			Tag:              tag,
			Status:           StatusSupported,
			CataloguedCommit: v.Commit,
			Major:            v.Major,
			Channel:          v.Channel,
			ImageRepo:        v.ImageRepo,
		})
	}
	return rows
}

func VersionEntries(rows []VersionStatus, includeAlpha bool) []types.SpliceVersionEntry {
	out := make([]types.SpliceVersionEntry, 0, len(rows))
	for _, r := range rows {
		if r.Channel == "alpha" && !includeAlpha {
			continue
		}
		out = append(out, versionEntry(r))
	}
	sort.SliceStable(out, func(i, j int) bool { return newestFirst(out[i].Tag, out[j].Tag) })
	return out
}

func newestFirst(a, b string) bool {
	_, aSemver := parseLeadingSemver(a)
	_, bSemver := parseLeadingSemver(b)
	if aSemver != bSemver {
		return aSemver
	}
	return compareTags(a, b) > 0
}

func versionEntry(r VersionStatus) types.SpliceVersionEntry {
	e := types.SpliceVersionEntry{
		Tag:            r.Tag,
		Status:         r.Status.String(),
		Channel:        r.Channel,
		Major:          r.Major,
		Commit:         r.CataloguedCommit,
		UpstreamCommit: r.UpstreamCommit,
		ImageRepo:      r.ImageRepo,
		V2Capable:      SupportsTokenStandardV2(r.Tag),
	}
	switch r.Status {
	case StatusDrifted:
		e.Note = "catalogue pin " + shortCommit(r.CataloguedCommit) +
			" differs from upstream " + shortCommit(r.UpstreamCommit) +
			" — re-review before re-using this tag"
	case StatusAvailable:
		e.Commit = r.UpstreamCommit
		e.Note = "run scripts/add-splice-version.sh " + r.Tag + " to adopt"
	case StatusCataloguedOnly:
		e.Note = "upstream no longer has this tag — kept for reproducibility"
	case StatusSupported:
		if r.Tag == LatestAlias {
			e.Status = "latest"
		}
	}
	return e
}
