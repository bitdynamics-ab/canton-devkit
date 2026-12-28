package preflight

import (
	"context"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

const timeout = 30 * time.Second

func Run(ctx context.Context, v splice.Version, needs types.LocalNetConfigMemory) types.PreflightReport {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rpt := docker.RunPreflight(ctx, docker.Options{
		DataDir:                registry.Root(),
		MinDiskBytes:           docker.DefaultMinDiskBytes,
		MinMemoryBytes:         max(splice.MinMemoryFor(v), needs.MinBytes),
		RecommendedMemoryBytes: max(splice.RecommendedMemoryFor(v), needs.RecommendedBytes),
	})

	return ForVersion(rpt, v)
}

func ForVersion(r *docker.Report, v splice.Version) types.PreflightReport {
	report := FromDocker(r)
	if !report.OK {
		report.Summary = "host does not meet Splice " + v.Tag + " requirements"
		report.ErrorCode = Code(r)
	} else if r.HasWarnings() {
		report.Summary = "host meets minimums for Splice " + v.Tag + " but raise resources for headroom"
	} else {
		report.Summary = "host ready for Splice " + v.Tag
	}
	return report
}
