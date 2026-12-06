package render

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
)

const (
	topologyInclude = `include required(file("/app/devkit/topology.conf"))`
	devkitMount     = "/app/devkit"
)

type mount struct {
	source string
	target string
}

type service struct {
	name     string
	env      [][2]string
	passed   []string
	mounts   []mount
	health   []string
	memLimit string
}

func quote(s string) string { return strconv.Quote(s) }

func hostPath(parts ...string) string {
	return strings.ReplaceAll(filepath.ToSlash(filepath.Join(parts...)), "$", "$$")
}

func (s *service) setenv(k, v string) { s.env = append(s.env, [2]string{k, v}) }

func (s *service) passenv(k string) { s.passed = append(s.passed, k) }

func (s *service) scale(r map[string]serviceResources) {
	scaled, ok := r[s.name]
	if !ok {
		return
	}
	s.memLimit = scaled.MemLimit
	if opts, ok := scaled.Environment[javaOptions]; ok {
		s.setenv(javaOptions, opts)
	}
}

func (s service) empty() bool {
	return len(s.env) == 0 && len(s.passed) == 0 && len(s.mounts) == 0 && len(s.health) == 0 && s.memLimit == ""
}

func (s service) write(b *strings.Builder) {
	b.WriteString("  " + s.name + ":\n")
	if len(s.env) > 0 || len(s.passed) > 0 {
		b.WriteString("    environment:\n")
		for _, kv := range s.env {
			b.WriteString("      " + kv[0] + ": " + quote(kv[1]) + "\n")
		}
		for _, k := range s.passed {
			b.WriteString("      " + k + ": null\n")
		}
	}
	if len(s.mounts) > 0 {
		b.WriteString("    volumes:\n")
		for _, m := range s.mounts {
			b.WriteString("      - type: bind\n")
			b.WriteString("        source: " + quote(m.source) + "\n")
			b.WriteString("        target: " + quote(m.target) + "\n")
			b.WriteString("        read_only: true\n")
		}
	}
	if len(s.health) > 0 {
		quoted := make([]string, len(s.health))
		for i, a := range s.health {
			quoted[i] = quote(a)
		}
		b.WriteString("    healthcheck:\n")
		b.WriteString("      test: [" + strings.Join(quoted, ", ") + "]\n")
	}
	if s.memLimit != "" {
		b.WriteString("    mem_limit: " + quote(s.memLimit) + "\n")
	}
}

func databaseEnv(db string) string {
	return "CREATE_DATABASE_DEVKIT_" + participants.EnvSegment(strings.TrimPrefix(db, "devkit-"))
}

func healthTest() []string { return []string{"CMD", "bash", devkitMount + "/health-check.sh"} }

func composeOverlay(p *types.TopologyPlan, v view, dir string, console bool, res map[string]serviceResources) []byte {
	postgres := service{name: "postgres"}
	for _, db := range p.Databases {
		postgres.setenv(databaseEnv(db), db)
	}
	postgres.scale(res)

	canton := service{name: "canton"}
	if len(v.Validators) > 0 || len(v.Generated) > 0 {
		canton.setenv("ADDITIONAL_CONFIG_DEVKIT_TOPOLOGY", topologyInclude)
		canton.mounts = append(canton.mounts, mount{hostPath(dir, "canton"), devkitMount})
	}
	canton.scale(res)

	splice := service{name: "splice"}
	nginx := service{name: "nginx"}
	if len(v.Validators) > 0 {
		canton.health = healthTest()
		splice.setenv("ADDITIONAL_CONFIG_DEVKIT_TOPOLOGY", topologyInclude)
		for _, val := range v.Validators {
			splice.setenv(onboardingSecretEnv(val), val.Name+"-validator-onboarding-secret")
			splice.setenv(partyHintEnv(val), val.PartyHintPrefix+"_${PARTY_HINT}")
		}
		splice.mounts = append(splice.mounts, mount{hostPath(dir, "splice"), devkitMount})
		splice.health = healthTest()
		nginx.mounts = append(nginx.mounts, mount{hostPath(dir, NginxConf), "/etc/nginx/templates/devkit-validators.conf.template"})
	}
	splice.scale(res)

	startup := service{name: "multi-sync-startup"}
	if console {
		startup.passenv("CANTON_PROTOCOL_VERSION")
		for _, r := range p.UpstreamRoles {
			if !r.On {
				seg := participants.EnvSegment(r.Name)
				startup.setenv("AUTH_"+seg+"_VALIDATOR_USER_NAME", LedgerUser)
				startup.setenv("AUTH_"+seg+"_AUDIENCE", Audience)
			}
		}
		startup.mounts = append(startup.mounts,
			mount{hostPath(dir, ConsoleConf), "/app/app.conf"},
			mount{"${LOCALNET_DIR}/conf/console/app.conf", devkitMount + "/upstream-console.conf"},
			mount{hostPath(dir, ConsoleScript), "/app/app-synchronizer.sc"},
			mount{hostPath(dir, ConsoleTokens), "/app/pre-startup/on/devkit-tokens.sh"},
		)
	}

	var b strings.Builder
	for _, s := range []service{postgres, canton, splice, nginx, startup} {
		if !s.empty() {
			s.write(&b)
		}
	}
	if b.Len() == 0 {
		return nil
	}
	return []byte("services:\n" + b.String())
}
