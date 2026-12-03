package buildinfo

import "testing"

func TestVersionIsDevUntilSet(t *testing.T) {
	if got := Version(); got != "dev" {
		t.Fatalf("Version() before SetVersion = %q, want dev", got)
	}
	t.Cleanup(func() { SetVersion("") })
	SetVersion("1.4.0")
	if got := Version(); got != "1.4.0" {
		t.Fatalf("Version() = %q, want 1.4.0", got)
	}
	SetVersion("")
	if got := Version(); got != "dev" {
		t.Fatalf("Version() after SetVersion(\"\") = %q, want dev", got)
	}
}
