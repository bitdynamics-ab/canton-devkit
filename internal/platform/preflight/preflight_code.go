package preflight

import "github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"

const (
	ErrCodeDockerDown         = "DOCKER_DOWN"
	ErrCodeDockerNotInstalled = "DOCKER_NOT_INSTALLED"
	ErrCodeComposeMissing     = "COMPOSE_V1_OR_MISSING"
	ErrCodeMemoryLow          = "DOCKER_MEMORY_LOW"
	ErrCodeDiskLow            = "DISK_LOW"
	ErrCodePreflightFailed    = "PREFLIGHT_FAILED"
)

func Code(r *docker.Report) string {
	for _, c := range r.Results {
		if c.Status != docker.StatusFail {
			continue
		}
		switch c.Name {
		case "Docker CLI":
			return ErrCodeDockerNotInstalled
		case "Docker daemon":
			return ErrCodeDockerDown
		case "Docker Compose v2":
			return ErrCodeComposeMissing
		case "Docker memory":
			return ErrCodeMemoryLow
		case "Disk space":
			return ErrCodeDiskLow
		}
	}
	return ErrCodePreflightFailed
}
