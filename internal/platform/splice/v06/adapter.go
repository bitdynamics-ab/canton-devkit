package v06

import (
	"fmt"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

type Adapter struct{}

func New() *Adapter { return &Adapter{} }

func (*Adapter) MajorVersion() string { return "0.6" }

func (*Adapter) ComposeFiles() []string {
	// Order matters: resource-constraints.yaml merges over compose.yaml.
	return []string{"compose.yaml", "resource-constraints.yaml"}
}

func (*Adapter) EnvFiles() []string {
	return []string{"compose.env", "env/common.env"}
}

func (*Adapter) Profiles() []string {
	return []string{"sv", "app-provider", "app-user", "swagger-ui"}
}

func (a *Adapter) OverlayEnv(p splice.InstanceParams) map[string]string {
	imageTag := p.Version.Tag
	if p.Version.ImageTag != "" {
		imageTag = p.Version.ImageTag
	}
	env := map[string]string{
		"LOCALNET_DIR":     p.ProjectDir,
		"LOCALNET_ENV_DIR": filepath.Join(p.ProjectDir, "env"),
		"IMAGE_TAG":        imageTag,
		"DOCKER_NETWORK":   p.Name,
		"PARTY_HINT":       splice.PartyHintFor(p.Name),
	}
	if a.SupportsAlphaProtocol() {
		env["ALPHA_PROTOCOL_VERSION_ENV"] = filepath.Join(p.ProjectDir, "env", "alpha-protocol-version.env")
	}
	// Splice's compose env files default IMAGE_REPO to the stable
	// ghcr.io/digital-asset/decentralized-canton-sync/docker/ repo
	// (note the trailing slash — image strings in compose concat
	// `${IMAGE_REPO}<image-name>` without an intermediate separator,
	// so a missing slash produces `dockersv-web-ui` etc.).
	if p.Version.ImageRepo != "" {
		repo := p.Version.ImageRepo
		if repo[len(repo)-1] != '/' {
			repo += "/"
		}
		env["IMAGE_REPO"] = repo
	}
	if p.Ephemeral {
		// Empty (not "1"): `${TEST_PORT-DEFAULT}` returns DEFAULT only
		// when TEST_PORT is unset. Set-but-empty makes the expression
		// collapse to just the container port, so Docker assigns a
		// random host port.
		env["TEST_PORT"] = ""
	}
	for k, v := range p.UIPortOverrides {
		env[k] = fmt.Sprintf("%d", v)
	}
	return env
}

func (*Adapter) EndpointMap() map[string]int {
	return map[string]int{
		"app_user_ui":     2000,
		"app_provider_ui": 3000,
		"sv_ui":           4000,
		"postgres":        5432,
		"swagger_ui":      9090,
	}
}

func (*Adapter) EndpointServices() map[string]splice.ServicePort {
	return map[string]splice.ServicePort{
		"app_user_ui":     {Service: "nginx", ContainerPort: 2000},
		"app_provider_ui": {Service: "nginx", ContainerPort: 3000},
		"sv_ui":           {Service: "nginx", ContainerPort: 4000},
		"postgres":        {Service: "postgres", ContainerPort: 5432},
		"swagger_ui":      {Service: "swagger-ui", ContainerPort: 8080},
	}
}

func (*Adapter) SupportsAlphaProtocol() bool { return true }

func (*Adapter) CoreServices() []string {
	return splice.CoreServices()
}
