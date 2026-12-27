package harness

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

type CatalogueVersion struct {
	Tag     string `json:"tag"`
	Channel string `json:"channel"`
}

func NewestStable(versions []CatalogueVersion) (string, error) {
	newest, err := NewestPerLine(versions, "0.0")
	if err != nil {
		return "", err
	}
	return newest[0], nil
}

func NewestPerLine(versions []CatalogueVersion, from string) ([]string, error) {
	floor, ok := parseRelease(from + ".0")
	if !ok {
		return nil, fmt.Errorf("release line %q is not MAJOR.MINOR", from)
	}
	newest := map[[2]int][]int{}
	for _, v := range versions {
		if v.Channel != "" && v.Channel != "stable" {
			continue
		}
		release, ok := parseRelease(v.Tag)
		if !ok || slices.Compare(release, floor) < 0 {
			continue
		}
		line := [2]int{release[0], release[1]}
		if slices.Compare(release, newest[line]) > 0 {
			newest[line] = release
		}
	}
	if len(newest) == 0 {
		return nil, fmt.Errorf("no stable release from %s on among %d catalogue entries", from, len(versions))
	}
	releases := slices.SortedFunc(maps.Values(newest), func(a, b []int) int { return slices.Compare(b, a) })
	tags := make([]string, len(releases))
	for i, r := range releases {
		tags[i] = fmt.Sprintf("%d.%d.%d", r[0], r[1], r[2])
	}
	return tags, nil
}

func parseRelease(tag string) ([]int, bool) {
	parts := strings.Split(tag, ".")
	if len(parts) != 3 {
		return nil, false
	}
	out := make([]int, len(parts))
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		out[i] = n
	}
	return out, true
}
