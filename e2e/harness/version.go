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
	newest, err := NewestPerLine(versions, 1)
	if err != nil {
		return "", err
	}
	return newest[0], nil
}

func NewestPerLine(versions []CatalogueVersion, lines int) ([]string, error) {
	newest := map[[2]int][]int{}
	for _, v := range versions {
		if v.Channel != "" && v.Channel != "stable" {
			continue
		}
		release, ok := parseRelease(v.Tag)
		if !ok {
			continue
		}
		line := [2]int{release[0], release[1]}
		if slices.Compare(release, newest[line]) > 0 {
			newest[line] = release
		}
	}
	if lines < 1 || len(newest) < lines {
		return nil, fmt.Errorf("want %d release lines, the catalogue has %d with a stable release", lines, len(newest))
	}
	releases := slices.SortedFunc(maps.Values(newest), func(a, b []int) int { return slices.Compare(b, a) })
	tags := make([]string, lines)
	for i, r := range releases[:lines] {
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
