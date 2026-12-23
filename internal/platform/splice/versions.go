package splice

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// We hash the extracted tree rather than the raw tarball because
// GitHub regenerates source-tarballs lazily and the gzip metadata can
// drift, making a raw-gzip hash unreliable.
//
// Container images: this catalogue pins the source TREE, but the ghcr
// images Splice's compose pulls are referenced by mutable tags (a single
// shared IMAGE_TAG addresses ~6 distinct images, so per-image @sha256
// pinning via the compose env is not possible).
type Version struct {
	Tag        string `json:"tag"`
	Commit     string `json:"commit"`
	ContentSHA string `json:"content_sha"`
	Size       int64  `json:"size"`
	Major      string `json:"major"`

	// Values use decimal GB (1 GB = 10^9 bytes) so
	// "8 GB" in Docker Desktop satisfies min_memory_bytes of 8_000_000_000.
	MinMemoryBytes         uint64 `json:"min_memory_bytes,omitempty"`
	RecommendedMemoryBytes uint64 `json:"recommended_memory_bytes,omitempty"`

	Channel   string `json:"channel,omitempty"`
	ImageRepo string `json:"image_repo,omitempty"`
	ImageTag  string `json:"image_tag,omitempty"`
}

func (v Version) IsAlpha() bool { return v.Channel == "alpha" }

// Token Standard V2 shipped in Splice 0.6.11.
func SupportsTokenStandardV2(tag string) bool {
	if tag == "token-standard-v2" {
		return true
	}
	v, ok := parseLeadingSemver(tag)
	if !ok {
		return false
	}
	return v[0] > 0 || (v[0] == 0 && (v[1] > 6 || (v[1] == 6 && v[2] >= 11)))
}

//go:embed versions.json
var catalogueFile []byte

var catalogue struct {
	LatestAlias string    `json:"latest_alias"`
	Versions    []Version `json:"versions"`
}

var SupportedVersions map[string]Version

var LatestAlias string

func init() {
	if err := json.Unmarshal(catalogueFile, &catalogue); err != nil {
		panic(fmt.Sprintf("splice: parse embedded versions.json: %v", err))
	}
	SupportedVersions = make(map[string]Version, len(catalogue.Versions))
	for _, v := range catalogue.Versions {
		if _, dup := SupportedVersions[v.Tag]; dup {
			panic(fmt.Sprintf("splice: duplicate tag %q in versions.json", v.Tag))
		}
		if v.Commit == "" || v.ContentSHA == "" || v.Major == "" {
			panic(fmt.Sprintf("splice: incomplete entry for tag %q (commit/content_sha/major required)", v.Tag))
		}
		SupportedVersions[v.Tag] = v
	}
	LatestAlias = catalogue.LatestAlias
	if _, ok := SupportedVersions[LatestAlias]; !ok {
		panic(fmt.Sprintf("splice: latest_alias %q is not in versions list", LatestAlias))
	}
}

func Resolve(req string) (Version, error) {
	if req == "" || req == "latest" {
		req = LatestAlias
	}
	v, ok := SupportedVersions[req]
	if !ok {
		return Version{}, fmt.Errorf("%w: %q (curated tags: %s)",
			ErrUncuratedTag, req, strings.Join(Supported(), ", "))
	}
	return v, nil
}

func MinMemoryFor(v Version) uint64 {
	if v.MinMemoryBytes > 0 {
		return v.MinMemoryBytes
	}
	if m := strictestForMajor(v.Major, func(v Version) uint64 { return v.MinMemoryBytes }); m > 0 {
		return m
	}
	return defaultMinMemoryBytesFallback
}

func RecommendedMemoryFor(v Version) uint64 {
	if v.RecommendedMemoryBytes > 0 {
		return v.RecommendedMemoryBytes
	}
	if m := strictestForMajor(v.Major, func(v Version) uint64 { return v.RecommendedMemoryBytes }); m > 0 {
		return m
	}
	rec := defaultRecommendedMemoryBytesFallback
	if min := MinMemoryFor(v); rec < min {
		return min
	}
	return rec
}

func strictestForMajor(major string, field func(Version) uint64) uint64 {
	if major == "" {
		return 0
	}
	var max uint64
	for _, v := range SupportedVersions {
		if v.Major == major {
			if n := field(v); n > max {
				max = n
			}
		}
	}
	return max
}

const defaultMinMemoryBytesFallback uint64 = 8_000_000_000

const defaultRecommendedMemoryBytesFallback uint64 = 12_000_000_000

func Supported() []string {
	out := make([]string, 0, len(SupportedVersions))
	for k := range SupportedVersions {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return compareTags(out[i], out[j]) < 0 })
	return out
}

func compareTags(a, b string) int {
	va, oka := parseLeadingSemver(a)
	vb, okb := parseLeadingSemver(b)
	if oka && okb {
		for k := 0; k < 3; k++ {
			if va[k] != vb[k] {
				if va[k] < vb[k] {
					return -1
				}
				return 1
			}
		}
		return strings.Compare(a, b)
	}
	if oka != okb {
		if oka {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

func parseLeadingSemver(tag string) ([3]int, bool) {
	var v [3]int
	base := tag
	if i := strings.IndexAny(base, "-+"); i >= 0 {
		base = base[:i]
	}
	parts := strings.Split(base, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}
