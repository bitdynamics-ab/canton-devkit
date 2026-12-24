package snapshotfile

import (
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
)

func TestDataVolume(t *testing.T) {
	for suffix, ok := range map[string]bool{
		"postgres": true, "postgres-splice.v2_a": true,
		"": false, "../etc": false, "postgres:/etc": false, "a/b": false, "postgres\n": false,
	} {
		volume, err := DataVolume("canton-demo", &types.SnapshotDatabase{VolumeSuffix: suffix})
		if ok && (err != nil || volume != "canton-demo_"+suffix) || !ok && err == nil {
			t.Errorf("suffix %q: volume = %q, err = %v", suffix, volume, err)
		}
	}
}

func TestDataMountFollowsTheImageMajor(t *testing.T) {
	cases := map[string]string{
		"postgres:14":                       DataMountLegacy,
		"postgres:17.6-bookworm":            DataMountLegacy,
		"postgres:16-alpine@sha256:0f1e":    DataMountLegacy,
		"localhost:5000/postgres:14":        DataMountLegacy,
		"docker.io/library/postgres:9.6":    DataMountLegacy,
		"postgres:18":                       DataMountMajor18,
		"postgres:18.7-trixie@sha256:2ea8":  DataMountMajor18,
		"docker.io/library/postgres:19":     DataMountMajor18,
		"localhost:5000/postgres":           DataMountMajor18,
		"postgres":                          DataMountMajor18,
		"postgres:latest":                   DataMountMajor18,
		"postgres@sha256:2ea8630df176ad090": DataMountMajor18,
	}
	for image, want := range cases {
		if got := DataMountFor(image); got != want {
			t.Errorf("DataMountFor(%q) = %q, want %q", image, got, want)
		}
	}
}
