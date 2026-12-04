package localnet

import "testing"

func TestFormatPublishedPorts(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"published", `[{"URL":"127.0.0.1","TargetPort":5432,"PublishedPort":55150,"Protocol":"tcp"},{"URL":"127.0.0.1","TargetPort":5433,"PublishedPort":55151,"Protocol":"tcp"}]`, "55150, 55151"},
		{"ipv4 and ipv6 share a port", `[{"URL":"0.0.0.0","TargetPort":80,"PublishedPort":8080,"Protocol":"tcp"},{"URL":"::","TargetPort":80,"PublishedPort":8080,"Protocol":"tcp"}]`, "8080"},
		{"sorted", `[{"PublishedPort":55135},{"PublishedPort":55132}]`, "55132, 55135"},
		{"exposed only", `[{"URL":"","TargetPort":8080,"PublishedPort":0,"Protocol":"tcp"}]`, ""},
		{"none", `[]`, ""},
		{"null", `null`, ""},
		{"empty", ``, ""},
		{"go struct text", `[{127.0.0.1 2901 55122 tcp}]`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := formatPublishedPorts(c.in); got != c.want {
				t.Errorf("formatPublishedPorts(%s) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}
