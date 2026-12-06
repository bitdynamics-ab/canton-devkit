package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/splice"
)

func fixture(latest string) catalogue {
	versions := map[string]splice.Version{
		"0.8.3":             {Tag: "0.8.3", Major: "0.8"},
		"0.8.4":             {Tag: "0.8.4", Major: "0.8"},
		"0.9.1":             {Tag: "0.9.1", Major: "0.9"},
		"0.9.4":             {Tag: "0.9.4", Major: "0.9"},
		"0.10.0":            {Tag: "0.10.0", Major: "0.10"},
		"0.10.2":            {Tag: "0.10.2", Major: "0.10"},
		"token-standard-v2": {Tag: "token-standard-v2", Major: "0.6", Channel: "alpha"},
	}
	return catalogue{
		ascending: []string{"0.8.3", "0.8.4", "0.9.1", "0.9.4", "0.10.0", "0.10.2", "token-standard-v2"},
		versions:  versions,
		latest:    latest,
	}
}

func TestLanes(t *testing.T) {
	cases := []struct {
		lane, latest string
		want         []string
	}{
		{"weekly", "0.8.3", []string{"0.8.4", "0.9.4", "0.10.2"}},
		{"nightly", "0.8.3", []string{"0.8.3", "0.9.4", "0.10.2"}},
		{"nightly", "0.10.2", []string{"0.9.4", "0.10.2"}},
		{"nightly", "0.9.1", []string{"0.9.1", "0.9.4", "0.10.2"}},
	}
	for _, c := range cases {
		got, err := fixture(c.latest).lane(c.lane)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s lane with latest %s = %v, want %v", c.lane, c.latest, got, c.want)
		}
	}
}

func TestUnknownLaneFails(t *testing.T) {
	var out, errw bytes.Buffer
	if code := run([]string{"monthly"}, &out, &errw, fixture("0.8.3")); code != 2 || out.Len() != 0 || errw.Len() == 0 {
		t.Fatalf("run(monthly) = %d, stdout %q, stderr %q", code, out.String(), errw.String())
	}
	if code := run(nil, &out, &errw, fixture("0.8.3")); code != 2 {
		t.Fatalf("run() = %d, want 2", code)
	}
}

func TestEmbeddedCatalogueLanes(t *testing.T) {
	c := catalogue{splice.Supported(), splice.SupportedVersions, splice.LatestAlias}
	for _, lane := range []string{"nightly", "weekly"} {
		var out, errw bytes.Buffer
		if code := run([]string{lane}, &out, &errw, c); code != 0 {
			t.Fatalf("%s: exit %d: %s", lane, code, errw.String())
		}
		var tags []string
		if err := json.Unmarshal(out.Bytes(), &tags); err != nil {
			t.Fatalf("%s: %v: %q", lane, err, out.String())
		}
		if len(tags) == 0 {
			t.Fatalf("%s lane is empty", lane)
		}
		for _, tag := range tags {
			v, ok := splice.SupportedVersions[tag]
			if !ok || v.IsAlpha() {
				t.Errorf("%s lane has %q, which is not a stable catalogue tag", lane, tag)
			}
		}
		if lane == "nightly" && !slices.Contains(tags, splice.LatestAlias) {
			t.Errorf("nightly lane %v misses the latest alias %s", tags, splice.LatestAlias)
		}
	}
}
