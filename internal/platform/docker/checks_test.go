package docker

import (
	"strings"
	"testing"
)

func TestParseComposeVersion(t *testing.T) {
	cases := []struct {
		in   string
		want composeVersion
	}{
		{"2.24.4", composeVersion{2, 24, 4}},
		{"v2.30.1", composeVersion{2, 30, 1}},
		{"2.29.7-desktop.1", composeVersion{2, 29, 7}},
		{"5.0.2", composeVersion{5, 0, 2}},
		{" v2.24\n", composeVersion{2, 24, 0}},
		{"1", composeVersion{1, 0, 0}},
		{"2.24.4+build.7", composeVersion{2, 24, 4}},
	}
	for _, c := range cases {
		got, err := parseComposeVersion(c.in)
		if err != nil {
			t.Errorf("parseComposeVersion(%q) error: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("parseComposeVersion(%q) = %v, want %v", c.in, got, c.want)
		}
	}
	for _, bad := range []string{"", "dev", "2.x.1", "2.24.4.1", "2.-1.0"} {
		if _, err := parseComposeVersion(bad); err == nil {
			t.Errorf("parseComposeVersion(%q) = nil error, want an error", bad)
		}
	}
}

func TestComposeVersionResult(t *testing.T) {
	cases := []struct {
		version    string
		want       Status
		detailHas  string
		outdatedRx bool
	}{
		{"2.24.4", StatusOK, "v2.24.4", false},
		{"v2.30.1", StatusOK, "v2.30.1", false},
		{"2.29.7-desktop.1", StatusOK, "v2.29.7-desktop.1", false},
		{"5.0.2", StatusOK, "v5.0.2", false},
		{"2.24.3", StatusFail, "found v2.24.3; v2.24.4 or later", true},
		{"2.20.2", StatusFail, "found v2.20.2", true},
		{"1.29.2", StatusFail, "found version 1.29.2", false},
		{"garbage", StatusFail, "found version garbage", false},
	}
	for _, c := range cases {
		got := composeVersionResult(c.version)
		if got.Name != "Docker Compose v2" {
			t.Errorf("%s: Name = %q", c.version, got.Name)
		}
		if got.Status != c.want {
			t.Errorf("%s: Status = %v, want %v", c.version, got.Status, c.want)
		}
		if !strings.Contains(got.Detail, c.detailHas) {
			t.Errorf("%s: Detail = %q, want it to contain %q", c.version, got.Detail, c.detailHas)
		}
		if c.want == StatusFail {
			want := remediationComposeMissing()
			if c.outdatedRx {
				want = remediationComposeOutdated("v2.24.4")
			}
			if got.Remediation != want {
				t.Errorf("%s: Remediation = %q, want %q", c.version, got.Remediation, want)
			}
		}
	}
}

func TestComposeVersionLess(t *testing.T) {
	if !(composeVersion{2, 24, 3}).less(minComposeVersion) {
		t.Error("2.24.3 should be below the minimum")
	}
	if (composeVersion{2, 24, 4}).less(minComposeVersion) {
		t.Error("2.24.4 should meet the minimum")
	}
	if (composeVersion{2, 25, 0}).less(minComposeVersion) || (composeVersion{5, 0, 0}).less(minComposeVersion) {
		t.Error("later minors and majors should meet the minimum")
	}
	if !(composeVersion{2, 23, 9}).less(minComposeVersion) {
		t.Error("2.23.9 should be below the minimum")
	}
}
