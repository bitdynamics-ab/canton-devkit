package httpsec

import "testing"

func TestIsLoopbackHost(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		{"127.0.0.1", true},
		{"127.0.0.1:7777", true},
		{"127.0.0.53", true},
		{"localhost", true},
		{"localhost:7777", true},
		{"LocalHost:7777", true},
		{"::1", true},
		{"[::1]", true},
		{"[::1]:7777", true},
		{"evil.example.com", false},
		{"evil.example.com:7777", false},
		{"169.254.13.37:7777", false},
		{"10.0.0.5:7777", false},
		{"0.0.0.0:7777", false},
		{"", false},
		{"   ", false},
	}
	for _, c := range cases {
		if got := IsLoopbackHost(c.host); got != c.want {
			t.Errorf("IsLoopbackHost(%q) = %v, want %v", c.host, got, c.want)
		}
	}
}

func TestIsLoopbackHost_ExtraAllowed(t *testing.T) {
	if !IsLoopbackHost("10.0.0.5:7777", "10.0.0.5") {
		t.Error("explicitly-allowed bind host 10.0.0.5 should pass")
	}
	if !IsLoopbackHost("devbox.lan:7777", "devbox.lan") {
		t.Error("explicitly-allowed bind hostname should pass (case-insensitive)")
	}
	if IsLoopbackHost("evil.example.com:7777", "10.0.0.5") {
		t.Error("a non-allowed host must stay rejected even with an allowlist entry")
	}
	if !IsLoopbackHost("127.0.0.1:7777", "10.0.0.5") {
		t.Error("loopback must always pass")
	}
	if IsLoopbackHost("evil.example.com", "", "   ") {
		t.Error("blank allowlist entries must not allow arbitrary hosts")
	}
}

func TestCheckOriginAgainstHost(t *testing.T) {
	cases := []struct {
		name                  string
		origin, referer, host string
		wantErr               error
	}{
		{"match", "http://127.0.0.1:7777", "", "127.0.0.1:7777", nil},
		{"match via referer", "", "http://127.0.0.1:7777/x", "127.0.0.1:7777", nil},
		{"origin wins over referer", "http://127.0.0.1:7777", "http://evil.example.com", "127.0.0.1:7777", nil},
		{"cross origin", "https://evil.example.com", "", "127.0.0.1:7777", ErrOriginMismatch},
		{"missing host", "http://127.0.0.1:7777", "", "", ErrMissingHost},
		{"missing origin and referer", "", "", "127.0.0.1:7777", ErrMissingOrigin},
		{"malformed origin", "not-a-url", "", "127.0.0.1:7777", ErrMalformedOrigin},
		{"rebinding passes origin check", "http://evil.example.com:7777", "", "evil.example.com:7777", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := CheckOriginAgainstHost(c.origin, c.referer, c.host)
			if err != c.wantErr {
				t.Errorf("CheckOriginAgainstHost(%q,%q,%q) = %v, want %v",
					c.origin, c.referer, c.host, err, c.wantErr)
			}
		})
	}
}

func TestStripOriginToHost(t *testing.T) {
	cases := []struct{ in, want string }{
		{"http://127.0.0.1:7777/foo", "127.0.0.1:7777"},
		{"https://evil.example.com", "evil.example.com"},
		{"http://h:8080/a?b=c", "h:8080"},
		{"http://h?q", "h"},
		{"no-scheme-here", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := StripOriginToHost(c.in); got != c.want {
			t.Errorf("StripOriginToHost(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestHostsMatch(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"127.0.0.1:7777", "127.0.0.1:7777", true},
		{"127.0.0.1", "127.0.0.1:7777", true},
		{"127.0.0.1:7777", "127.0.0.1", true},
		{"127.0.0.1", "evil.example.com", false},
		{"127.0.0.1:7778", "127.0.0.1:7777", false},
	}
	for _, c := range cases {
		if got := HostsMatch(c.a, c.b); got != c.want {
			t.Errorf("HostsMatch(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
