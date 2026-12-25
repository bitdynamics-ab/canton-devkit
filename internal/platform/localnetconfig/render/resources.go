package render

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/localnetconfig"
)

const (
	javaOptions          = "_JAVA_OPTIONS"
	participantBaseline  = 3
	synchronizerBaseline = 1
)

type increment struct {
	limitMiB int
	heapMiB  int
}

var (
	perParticipant  = map[string]increment{"canton": {512, 384}, "splice": {128, 128}, "postgres": {384, 0}}
	perSynchronizer = map[string]increment{"canton": {512, 384}, "postgres": {128, 0}}
	scaledServices  = []string{"postgres", "canton", "splice"}
	memSize         = regexp.MustCompile(`^(\d+)([mg])b?$`)
	maxHeap         = regexp.MustCompile(`-Xmx(\d+)m`)
)

type serviceResources struct {
	MemLimit    string            `yaml:"mem_limit"`
	Environment map[string]string `yaml:"environment"`
}

type resourceFile struct {
	Services map[string]serviceResources `yaml:"services"`
}

func runningSynchronizers(p *types.LocalNetConfigPlan) int {
	n := 0
	for _, s := range p.Synchronizers {
		if s.Origin == localnetconfig.OriginGenerated {
			n++
		}
	}
	for _, r := range p.UpstreamRoles {
		if r.Name == localnetconfig.AppProvider && r.On {
			n++
		}
	}
	return n
}

func parseMiB(s string) (int, error) {
	m := memSize.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return 0, fmt.Errorf("unsupported memory size %q", s)
	}
	n, _ := strconv.Atoi(m[1])
	if m[2] == "g" {
		n *= 1024
	}
	return n, nil
}

func scaleResources(p *types.LocalNetConfigPlan, upstream []byte) (map[string]serviceResources, error) {
	extraParticipants := max(0, len(p.Nodes)-participantBaseline)
	extraSynchronizers := max(0, runningSynchronizers(p)-synchronizerBaseline)
	if upstream == nil || extraParticipants+extraSynchronizers == 0 {
		return nil, nil
	}
	var f resourceFile
	if err := yaml.Unmarshal(upstream, &f); err != nil {
		return nil, fmt.Errorf("read the upstream resource limits: %w", err)
	}
	out := map[string]serviceResources{}
	for _, svc := range scaledServices {
		limit := perParticipant[svc].limitMiB*extraParticipants + perSynchronizer[svc].limitMiB*extraSynchronizers
		heap := perParticipant[svc].heapMiB*extraParticipants + perSynchronizer[svc].heapMiB*extraSynchronizers
		if limit == 0 {
			continue
		}
		base, ok := f.Services[svc]
		if !ok {
			return nil, fmt.Errorf("the upstream resource limits have no entry for %s", svc)
		}
		baseLimit, err := parseMiB(base.MemLimit)
		if err != nil {
			return nil, fmt.Errorf("the upstream memory limit for %s: %w", svc, err)
		}
		scaled := serviceResources{MemLimit: strconv.Itoa(baseLimit+limit) + "m"}
		if heap > 0 {
			opts := base.Environment[javaOptions]
			m := maxHeap.FindStringSubmatch(opts)
			if m == nil {
				return nil, fmt.Errorf("the upstream Java options for %s set no -Xmx in megabytes: %q", svc, opts)
			}
			baseHeap, _ := strconv.Atoi(m[1])
			scaled.Environment = map[string]string{javaOptions: strings.Replace(opts, m[0], "-Xmx"+strconv.Itoa(baseHeap+heap)+"m", 1)}
		}
		out[svc] = scaled
	}
	return out, nil
}
