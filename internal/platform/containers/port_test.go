package containers

import "testing"

func TestParsePublishedPort(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want int
		err  bool
	}{
		{"ipv4 happy", "0.0.0.0:53020\n", 53020, false},
		{"ipv6 happy", "[::]:53020\n", 53020, false},
		{"loopback ipv4", "127.0.0.1:54011\n", 54011, false},
		{"loopback ipv6", "[::1]:54011\n", 54011, false},
		{"dual stack — ipv4 first", "0.0.0.0:53020\n[::]:53020\n", 53020, false},
		{"dual stack — ipv6 first", "[::]:53020\n0.0.0.0:53020\n", 53020, false},
		{"trailing whitespace", "  0.0.0.0:53020  \n", 53020, false},
		{"empty", "", 0, true},
		{"whitespace only", "  \n\n", 0, true},
		{"missing colon", "0.0.0.0\n", 0, true},
		{"non-numeric port", "0.0.0.0:abc\n", 0, true},
		{"port out of range — zero", "0.0.0.0:0\n", 0, true},
		{"port out of range — too high", "0.0.0.0:99999\n", 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParsePublishedPort(tc.in)
			if tc.err {
				if err == nil {
					t.Errorf("want error for %q, got %d", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Errorf("unexpected error for %q: %v", tc.in, err)
				return
			}
			if got != tc.want {
				t.Errorf("ParsePublishedPort(%q) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}
