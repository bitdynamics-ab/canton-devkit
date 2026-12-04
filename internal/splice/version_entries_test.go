package splice

import (
	"strings"
	"testing"
)

func TestVersionEntries_MapsStatusesAndNotes(t *testing.T) {
	rows := []VersionStatus{
		{Tag: LatestAlias, Status: StatusSupported, CataloguedCommit: "aaaaaaaaaaaa", Major: "0.8"},
		{Tag: "0.9.4", Status: StatusDrifted, CataloguedCommit: "bbbbbbbbbbbb", UpstreamCommit: "cccccccccccc", Major: "0.9"},
		{Tag: "9.9.9", Status: StatusAvailable, UpstreamCommit: "dddddddddddd"},
		{Tag: "0.4.1", Status: StatusCataloguedOnly, CataloguedCommit: "eeeeeeeeeeee", Major: "0.4"},
		{Tag: "token-standard-v2", Status: StatusSupported, Channel: "alpha", ImageRepo: "ghcr.io/example/dev"},
	}
	byTag := map[string]int{}
	entries := VersionEntries(rows, true)
	for i, e := range entries {
		byTag[e.Tag] = i
	}
	if len(entries) != len(rows) {
		t.Fatalf("got %d entries, want %d", len(entries), len(rows))
	}
	latest := entries[byTag[LatestAlias]]
	if latest.Status != "latest" || latest.Note != "" {
		t.Errorf("latest entry = %+v", latest)
	}
	drifted := entries[byTag["0.9.4"]]
	if drifted.Status != "drifted" || drifted.Commit != "bbbbbbbbbbbb" || drifted.UpstreamCommit != "cccccccccccc" ||
		!strings.Contains(drifted.Note, "bbbbbbbb") || !strings.Contains(drifted.Note, "cccccccc") {
		t.Errorf("drifted entry = %+v", drifted)
	}
	available := entries[byTag["9.9.9"]]
	if available.Status != "available" || available.Commit != "dddddddddddd" ||
		available.Note != "run scripts/add-splice-version.sh 9.9.9 to adopt" {
		t.Errorf("available entry = %+v", available)
	}
	if got := entries[byTag["0.4.1"]]; got.Status != "catalogued-only" || got.Note == "" {
		t.Errorf("catalogued-only entry = %+v", got)
	}
	alpha := entries[byTag["token-standard-v2"]]
	if alpha.Channel != "alpha" || alpha.ImageRepo != "ghcr.io/example/dev" || !alpha.V2Capable {
		t.Errorf("alpha entry = %+v", alpha)
	}
	if entries[0].Tag != "9.9.9" {
		t.Errorf("first entry = %q, want the newest tag first", entries[0].Tag)
	}
	if entries[len(entries)-1].Tag != "token-standard-v2" {
		t.Errorf("last entry = %q, want the non-semver tag last", entries[len(entries)-1].Tag)
	}
}

func TestVersionEntries_DropsAlphaUnlessAsked(t *testing.T) {
	rows := []VersionStatus{
		{Tag: "0.8.1", Status: StatusSupported},
		{Tag: "token-standard-v2", Status: StatusSupported, Channel: "alpha"},
	}
	if got := VersionEntries(rows, false); len(got) != 1 || got[0].Tag != "0.8.1" {
		t.Errorf("without alpha = %+v", got)
	}
}

func TestCatalogueRows_CoversTheCatalogue(t *testing.T) {
	rows := CatalogueRows()
	if len(rows) != len(SupportedVersions) {
		t.Fatalf("got %d rows, want %d", len(rows), len(SupportedVersions))
	}
	for _, r := range rows {
		v := SupportedVersions[r.Tag]
		if r.Status != StatusSupported || r.CataloguedCommit != v.Commit || r.Channel != v.Channel {
			t.Errorf("row %+v does not match catalogue entry %+v", r, v)
		}
	}
}
