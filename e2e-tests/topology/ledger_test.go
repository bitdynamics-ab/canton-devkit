package topology

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
)

func localPartyWithPrefix(c *ledger.Client, prefix string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := c.ListKnownParties(ctx)
	if err != nil {
		return "", err
	}
	var seen []string
	for _, p := range resp.GetPartyDetails() {
		seen = append(seen, p.GetParty())
		if p.GetIsLocal() && strings.HasPrefix(p.GetParty(), prefix) {
			return p.GetParty(), nil
		}
	}
	return "", fmt.Errorf("no local party with prefix %q among %v", prefix, seen)
}

func connectedAliases(c *ledger.Client, party string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := c.ConnectedSynchronizers(ctx, party)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, s := range resp.GetConnectedSynchronizers() {
		out[s.GetSynchronizerAlias()] = s.GetSynchronizerId()
	}
	return out, nil
}

func requireAliases(got map[string]string, want ...string) error {
	for _, w := range want {
		if _, ok := got[w]; !ok {
			keys := make([]string, 0, len(got))
			for k := range got {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			return fmt.Errorf("synchronizer %q not connected; connected: %v", w, keys)
		}
	}
	return nil
}
