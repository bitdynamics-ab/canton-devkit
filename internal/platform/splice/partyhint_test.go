package splice

import "testing"

func TestPartyHintFor(t *testing.T) {
	cases := []struct {
		name, want string
	}{
		{"alice", "alice-localparty-1"},
		{"diag", "diag-localparty-1"},
		{"ci", "ci-localparty-1"},

		{"ci-local", "ci_local-localparty-1"},
		{"my-test-stack", "my_test_stack-localparty-1"},

		{"a-b-c-d", "a_b_c_d-localparty-1"},
	}
	for _, c := range cases {
		got := PartyHintFor(c.name)
		if got != c.want {
			t.Errorf("PartyHintFor(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPartyHintFor_LocksSpliceContract(t *testing.T) {
	for _, name := range []string{"alice", "ci-local", "my-test-stack"} {
		final := "app_user_" + PartyHintFor(name)
		segments := 1
		for _, ch := range final {
			if ch == '-' {
				segments++
			}
		}
		if segments != 3 {
			t.Errorf("PartyHintFor(%q) → app_user_%s has %d hyphen-segments, want 3 (Splice would reject with INVALID_ARGUMENT)",
				name, PartyHintFor(name), segments)
		}
	}
}

func TestPartyHint_PrefersTheIdentity(t *testing.T) {
	if got := (InstanceParams{Name: "ci-2"}).PartyHint(); got != "ci_2-localparty-1" {
		t.Errorf("without an identity: %q", got)
	}
	if got := (InstanceParams{Name: "ci-2", Identity: "ci-main"}).PartyHint(); got != "ci_main-localparty-1" {
		t.Errorf("with an identity: %q", got)
	}
}
