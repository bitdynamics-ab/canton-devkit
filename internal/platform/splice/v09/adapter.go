package v09

import (
	"fmt"
	"path/filepath"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"
)

type Adapter struct{}

func New() *Adapter { return &Adapter{} }

func (*Adapter) MajorVersion() string { return "0.9" }

func (*Adapter) ComposeFiles() []string {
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
	if p.Version.ImageRepo != "" {
		repo := p.Version.ImageRepo
		if repo[len(repo)-1] != '/' {
			repo += "/"
		}
		env["IMAGE_REPO"] = repo
	}
	if p.Ephemeral {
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
