package ledger

import "testing"

func TestRedactJWTs(t *testing.T) {
	for in, want := range map[string]string{
		"HTTP 401: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1In0.c2ln-_x rejected": "HTTP 401: Bearer [redacted-jwt] rejected",
		"eyJh.eyJi.c, eyJd.eyJl.f":        "[redacted-jwt], [redacted-jwt]",
		"no token here: eyJ is not a JWT": "no token here: eyJ is not a JWT",
	} {
		if got := RedactJWTs(in); got != want {
			t.Errorf("RedactJWTs(%q) = %q, want %q", in, got, want)
		}
	}
}
