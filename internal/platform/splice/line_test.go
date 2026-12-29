package splice

import "testing"

func TestIsNewerLine(t *testing.T) {
	for _, tc := range []struct {
		line, than string
		want       bool
	}{
		{"0.13", "0.12", true},
		{"0.10", "0.9", true},
		{"1.0", "0.12", true},
		{"0.12", "0.12", false},
		{"0.9", "0.10", false},
		{"0.4", "0.12", false},
		{"", "0.12", false},
		{"0.99999999999999999999", "0.12", false},
	} {
		if got := IsNewerLine(tc.line, tc.than); got != tc.want {
			t.Errorf("IsNewerLine(%q, %q) = %v, want %v", tc.line, tc.than, got, tc.want)
		}
	}
}
