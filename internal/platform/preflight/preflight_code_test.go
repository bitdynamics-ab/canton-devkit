package preflight

import (
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
)

func TestCode(t *testing.T) {
	mk := func(results ...docker.CheckResult) *docker.Report {
		return &docker.Report{Results: results}
	}
	fail := func(name types.CheckName) docker.CheckResult {
		return docker.CheckResult{Name: name, Status: docker.StatusFail}
	}
	pass := func(name types.CheckName) docker.CheckResult {
		return docker.CheckResult{Name: name, Status: docker.StatusOK}
	}

	cases := []struct {
		name   string
		report *docker.Report
		want   string
	}{
		{
			name: "Docker CLI missing wins over everything else",
			report: mk(
				fail("Docker CLI"),
				fail("Docker memory"),
				fail("Disk space"),
			),
			want: ErrCodeDockerNotInstalled,
		},
		{
			name: "Docker daemon down beats memory/disk/compose",
			report: mk(
				pass("Docker CLI"),
				fail("Docker daemon"),
				fail("Docker memory"),
				fail("Disk space"),
			),
			want: ErrCodeDockerDown,
		},
		{
			name: "Compose v1 beats memory/disk",
			report: mk(
				pass("Docker CLI"),
				pass("Docker daemon"),
				fail("Docker Compose v2"),
				fail("Docker memory"),
			),
			want: ErrCodeComposeMissing,
		},
		{
			name: "Memory beats disk",
			report: mk(
				pass("Docker CLI"),
				fail("Docker memory"),
				fail("Disk space"),
			),
			want: ErrCodeMemoryLow,
		},
		{
			name:   "Disk alone",
			report: mk(pass("Docker CLI"), fail("Disk space")),
			want:   ErrCodeDiskLow,
		},
		{
			name:   "Unknown failing check name → generic catch-all",
			report: mk(docker.CheckResult{Name: "Future check", Status: docker.StatusFail}),
			want:   ErrCodePreflightFailed,
		},
		{
			name:   "Empty report → catch-all (defensive — caller shouldn't call this on OK)",
			report: mk(),
			want:   ErrCodePreflightFailed,
		},
		{
			name:   "All passing → catch-all (same as empty — defensive)",
			report: mk(pass("Docker CLI"), pass("Docker daemon")),
			want:   ErrCodePreflightFailed,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Code(c.report)
			if got != c.want {
				t.Errorf("Code() = %q, want %q",
					got, c.want)
			}
		})
	}
}
