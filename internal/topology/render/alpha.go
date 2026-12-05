package render

import (
	"slices"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/participants"
)

const alphaParticipantPrefix = "canton.participants."

func filterAlphaEnv(upstream []byte, keep []string) []byte {
	present := map[string]bool{}
	perParticipant := false
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(string(upstream)), "\n") {
		_, value, ok := strings.Cut(line, "=")
		if !ok || !strings.HasPrefix(value, alphaParticipantPrefix) {
			lines = append(lines, line)
			continue
		}
		perParticipant = true
		name, _, _ := strings.Cut(strings.TrimPrefix(value, alphaParticipantPrefix), ".")
		if slices.Contains(keep, name) {
			lines = append(lines, line)
			present[name] = true
		}
	}
	for _, p := range keep {
		if perParticipant && !present[p] {
			lines = append(lines, "ADDITIONAL_CONFIG_ALPHA_VERSION_SUPPORT_PARTICIPANTS_"+participants.EnvSegment(p)+"="+alphaParticipantPrefix+p+".parameters.alpha-version-support=yes")
		}
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}
