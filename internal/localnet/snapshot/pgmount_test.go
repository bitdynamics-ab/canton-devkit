package snapshot

import "testing"

func TestPostgresDataMountFollowsTheImageMajor(t *testing.T) {
	cases := map[string]string{
		"postgres:14":                       pgDataMountLegacy,
		"postgres:17.6-bookworm":            pgDataMountLegacy,
		"postgres:16-alpine@sha256:0f1e":    pgDataMountLegacy,
		"localhost:5000/postgres:14":        pgDataMountLegacy,
		"docker.io/library/postgres:9.6":    pgDataMountLegacy,
		"postgres:18":                       pgDataMountMajor18,
		"postgres:18.7-trixie@sha256:2ea8":  pgDataMountMajor18,
		"docker.io/library/postgres:19":     pgDataMountMajor18,
		"localhost:5000/postgres":           pgDataMountMajor18,
		"postgres":                          pgDataMountMajor18,
		"postgres:latest":                   pgDataMountMajor18,
		"postgres@sha256:2ea8630df176ad090": pgDataMountMajor18,
	}
	for image, want := range cases {
		if got := postgresDataMount(image); got != want {
			t.Errorf("postgresDataMount(%q) = %q, want %q", image, got, want)
		}
	}
}
