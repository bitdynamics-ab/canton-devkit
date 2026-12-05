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
	name   string
	env    [][2]string
	mounts []mount
}

func quote(s string) string { return strconv.Quote(s) }

func hostPath(parts ...string) string {
	return strings.ReplaceAll(filepath.ToSlash(filepath.Join(parts...)), "$", "$$")
}

func (s *service) setenv(k, v string) { s.env = append(s.env, [2]string{k, v}) }

func (s service) empty() bool {
	return len(s.env) == 0 && len(s.mounts) == 0
}

func (s service) write(b *strings.Builder) {
	b.WriteString("  " + s.name + ":\n")
	if len(s.env) > 0 {
		b.WriteString("    environment:\n")
		for _, kv := range s.env {
			b.WriteString("      " + kv[0] + ": " + quote(kv[1]) + "\n")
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
}

func databaseEnv(db string) string {
	return "CREATE_DATABASE_DEVKIT_" + participants.EnvSegment(strings.TrimPrefix(db, "devkit-"))
}

func composeOverlay(p *types.TopologyPlan, v view, dir string) []byte {
	postgres := service{name: "postgres"}
	for _, n := range p.Nodes {
		for _, db := range n.Databases {
			postgres.setenv(databaseEnv(db), db)
		}
	}

	canton := service{name: "canton"}
	splice := service{name: "splice"}
	if len(v.Validators) > 0 {
		canton.setenv("ADDITIONAL_CONFIG_DEVKIT_TOPOLOGY", topologyInclude)
		canton.mounts = append(canton.mounts, mount{hostPath(dir, "canton"), devkitMount})
		splice.setenv("ADDITIONAL_CONFIG_DEVKIT_TOPOLOGY", topologyInclude)
		for _, val := range v.Validators {
			splice.setenv(onboardingSecretEnv(val), val.Name+"-validator-onboarding-secret")
			splice.setenv(partyHintEnv(val), val.PartyHintPrefix+"_${PARTY_HINT}")
		}
		splice.mounts = append(splice.mounts, mount{hostPath(dir, "splice"), devkitMount})
	}

	var b strings.Builder
	for _, s := range []service{postgres, canton, splice} {
		if !s.empty() {
			s.write(&b)
		}
	}
	if b.Len() == 0 {
		return nil
	}
	return []byte("services:\n" + b.String())
}
