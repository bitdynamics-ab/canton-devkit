package localnetconfig

import "testing"

func TestSpliceMajor(t *testing.T) {
	for tag, want := range map[string]string{
		"0.10.2":   "0.10",
		"0.9.4":    "0.9",
		"0.42.7":   "0.42",
		"nightly":  "",
		"0.10.2-x": "",
	} {
		if got := SpliceMajor(tag); got != want {
			t.Errorf("SpliceMajor(%q) = %q, want %q", tag, got, want)
		}
	}
}
