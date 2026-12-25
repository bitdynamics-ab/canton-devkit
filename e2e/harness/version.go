package harness

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type CatalogueVersion struct {
	Tag     string `json:"tag"`
	Channel string `json:"channel"`
}

func NewestStable(versions []CatalogueVersion) (string, error) {
	newest, best := "", []int(nil)
	for _, v := range versions {
		if v.Channel != "" && v.Channel != "stable" {
			continue
		}
		parsed, ok := parseRelease(v.Tag)
		if ok && slices.Compare(parsed, best) > 0 {
			newest, best = v.Tag, parsed
		}
	}
	if newest == "" {
		return "", fmt.Errorf("no stable release among %d catalogue entries", len(versions))
	}
	return newest, nil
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
