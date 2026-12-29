package splice

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestAlphaChannelEntryShape(t *testing.T) {
	var sawAlpha bool
	for tag, v := range SupportedVersions {
		if !v.IsAlpha() {
			if v.Channel != "" && v.Channel != "stable" {
				t.Errorf("%s: unexpected Channel %q (only \"\" / \"stable\" / \"alpha\" are valid)", tag, v.Channel)
			}
			continue
		}
		sawAlpha = true
		if v.ImageRepo == "" {
			t.Errorf("%s: alpha entry must set ImageRepo (otherwise IMAGE_REPO override is a no-op and the user pulls stable images on an alpha branch)", tag)
		}
		if v.ContentSHA == "" || v.Commit == "" {
			t.Errorf("%s: alpha entry still requires Commit + ContentSHA for integrity verification", tag)
		}
	}
	if !sawAlpha {
		t.Skip("no alpha-channel entries in the catalogue (acceptable if V2 has been promoted to stable)")
	}
}

func TestCatalogueKeepsTheNewestThreeLines(t *testing.T) {
	if lines := SupportedLines(); len(lines) != 3 {
		t.Errorf("catalogue lines = %v, want 3; scripts/add-splice-version.sh drops the oldest", lines)
	}
	for tag, v := range SupportedVersions {
		if !slices.Contains(SupportedLines(), v.Major) {
			t.Errorf("%s is on line %s, which has no stable release", tag, v.Major)
		}
	}
}

func TestSupportsTokenStandardV2(t *testing.T) {
	tests := []struct {
		tag  string
		want bool
	}{
		{"0.5.18", false},
		{"0.6.10", false},
		{"0.6.11", true},
		{"0.6.12", true},
		{"0.7.0", true},
		{"0.8.0", true},
		{"0.8.1", true},
		{"1.0.0", true},
		{"token-standard-v2", true},
		{"latest", false},
		{"invalid", false},
	}
	for _, tt := range tests {
		if got := SupportsTokenStandardV2(tt.tag); got != tt.want {
			t.Errorf("SupportsTokenStandardV2(%q) = %v, want %v", tt.tag, got, tt.want)
		}
	}
}

func TestResolveSupportedTag(t *testing.T) {
	for tag := range SupportedVersions {
		v, err := Resolve(tag)
		if err != nil {
			t.Errorf("Resolve(%q): %v", tag, err)
			continue
		}
		if v.Tag != tag {
			t.Errorf("Resolve(%q) returned Tag=%q", tag, v.Tag)
		}
		if v.Commit == "" {
			t.Errorf("Resolve(%q) has empty Commit — every curated entry must be pinned to an immutable commit SHA", tag)
		}
		if v.ContentSHA == "" {
			t.Errorf("Resolve(%q) has empty ContentSHA — every curated entry must be content-hashed", tag)
		}
		if v.Major == "" {
			t.Errorf("Resolve(%q) has empty Major — needed for adapter routing", tag)
		}
	}
}

func TestVersionsJSONIsValid(t *testing.T) {
	for tag, v := range SupportedVersions {
		if len(v.Commit) != 40 {
			t.Errorf("%q: commit %q is not a 40-char git SHA", tag, v.Commit)
		}
		if len(v.ContentSHA) != 64 {
			t.Errorf("%q: content_sha %q is not a 64-char SHA-256 hex", tag, v.ContentSHA)
		}
	}
}

func TestResolveLatestAndEmpty(t *testing.T) {
	for _, in := range []string{"latest", ""} {
		v, err := Resolve(in)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", in, err)
		}
		if v.Tag != LatestAlias {
			t.Errorf("Resolve(%q) Tag = %q, want %q", in, v.Tag, LatestAlias)
		}
	}
}

func TestResolveUnsupported(t *testing.T) {
	_, err := Resolve("9.99.99")
	if err == nil {
		t.Fatal("expected error for unsupported version")
	}
	if !errors.Is(err, ErrUncuratedTag) {
		t.Errorf("expected ErrUncuratedTag, got %v", err)
	}
	if !strings.Contains(err.Error(), "curated tags:") {
		t.Errorf("error should list curated tags, got %v", err)
	}
}

func TestLatestAliasIsInSupported(t *testing.T) {
	if _, ok := SupportedVersions[LatestAlias]; !ok {
		t.Fatalf("LatestAlias %q is not in SupportedVersions — would break --version latest", LatestAlias)
	}
}

func TestLatestAliasIsNewestStable(t *testing.T) {
	newest := ""
	for tag, v := range SupportedVersions {
		if v.Channel != "" && v.Channel != "stable" {
			continue
		}
		if newest == "" || compareTags(tag, newest) > 0 {
			newest = tag
		}
	}
	if LatestAlias != newest {
		t.Errorf("latest_alias = %q, want the newest stable release %q; scripts/add-splice-version.sh sets it", LatestAlias, newest)
	}
}

func TestMemoryFor_UncuratedInheritsMajorFloor(t *testing.T) {
	SupportedVersions["9.8.0"] = Version{Tag: "9.8.0", Major: "9.8", MinMemoryBytes: 16_000_000_000, RecommendedMemoryBytes: 20_000_000_000}
	t.Cleanup(func() { delete(SupportedVersions, "9.8.0") })
	uncurated := Version{Tag: "9.8.1-rc.1", Major: "9.8"}
	if got := MinMemoryFor(uncurated); got != 16_000_000_000 {
		t.Errorf("MinMemoryFor = %d, want the floor of its line", got)
	}
	if got := RecommendedMemoryFor(uncurated); got != 20_000_000_000 {
		t.Errorf("RecommendedMemoryFor = %d, want the floor of its line", got)
	}
}

func TestMemoryFloorsByReleaseLine(t *testing.T) {
	for _, c := range []struct {
		version          Version
		min, recommended uint64
	}{
		{SupportedVersions[LatestAlias], 8_000_000_000, 12_000_000_000},
		{Version{Tag: "9.9.9", Major: "9.9"}, 8_000_000_000, 12_000_000_000},
	} {
		if got := MinMemoryFor(c.version); got != c.min {
			t.Errorf("MinMemoryFor(%q) = %d, want %d", c.version.Tag, got, c.min)
		}
		if got := RecommendedMemoryFor(c.version); got != c.recommended {
			t.Errorf("RecommendedMemoryFor(%q) = %d, want %d", c.version.Tag, got, c.recommended)
		}
	}
}

func TestMinMemoryFor_UnknownMajorFallsBackToDefault(t *testing.T) {
	for _, v := range []Version{
		{Tag: "9.9.9", Major: "9.9"},
		{Tag: "weird", Major: ""},
		{},
	} {
		if got := MinMemoryFor(v); got != defaultMinMemoryBytesFallback {
			t.Errorf("MinMemoryFor(%+v) = %d, want default %d", v, got, defaultMinMemoryBytesFallback)
		}
		if got := RecommendedMemoryFor(v); got != defaultRecommendedMemoryBytesFallback {
			t.Errorf("RecommendedMemoryFor(%+v) = %d, want default %d", v, got, defaultRecommendedMemoryBytesFallback)
		}
	}
}

func TestMinMemoryFor_ExplicitOverrideWins(t *testing.T) {
	v := Version{Tag: "custom", Major: "0.6", MinMemoryBytes: 16_000_000_000, RecommendedMemoryBytes: 20_000_000_000}
	if got := MinMemoryFor(v); got != 16_000_000_000 {
		t.Errorf("MinMemoryFor explicit = %d, want 16e9", got)
	}
	if got := RecommendedMemoryFor(v); got != 20_000_000_000 {
		t.Errorf("RecommendedMemoryFor explicit = %d, want 20e9", got)
	}
}

func TestRecommendedMemoryFor_NeverBelowMin(t *testing.T) {
	v := Version{Tag: "custom", Major: "orphan-major", MinMemoryBytes: 14_000_000_000}
	if got := RecommendedMemoryFor(v); got != 14_000_000_000 {
		t.Errorf("RecommendedMemoryFor(min-only) = %d, want raised to MinMemoryFor %d", got, 14_000_000_000)
	}
}

func TestSupportedIsSorted(t *testing.T) {
	got := Supported()
	for i := 1; i < len(got); i++ {
		if compareTags(got[i-1], got[i]) > 0 {
			t.Errorf("Supported() not in version order: %v", got)
			break
		}
	}
}

func TestSupportedOrderIsNumeric(t *testing.T) {
	got := Supported()
	pos := map[string]int{}
	for i, tag := range got {
		pos[tag] = i
	}
	for _, pair := range [][2]string{{"0.9.4", "0.10.0"}, {"0.10.6", "0.11.0"}} {
		lo, okLo := pos[pair[0]]
		hi, okHi := pos[pair[1]]
		if okLo && okHi && lo > hi {
			t.Errorf("Supported() ordered %q after %q: %v", pair[0], pair[1], got)
		}
	}
}

func TestCompareTags(t *testing.T) {
	cases := []struct {
		a, b     string
		wantSign int
	}{
		{"0.6.9", "0.6.10", -1},
		{"0.6.10", "0.6.9", 1},
		{"0.6.4", "0.6.4", 0},
		{"0.5.18", "0.6.3", -1},
		{"0.6.11", "token-standard-v2", -1},
		{"token-standard-v2", "0.6.3", 1},
	}
	for _, c := range cases {
		got := compareTags(c.a, c.b)
		if (got < 0) != (c.wantSign < 0) || (got > 0) != (c.wantSign > 0) {
			t.Errorf("compareTags(%q, %q) = %d, want sign %d", c.a, c.b, got, c.wantSign)
		}
	}
}
