package token

import (
	"fmt"
	"strconv"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/vhost"
)

func resolveRegistryURL(instance, override string) (baseURL, hostHeader string, err error) {
	if override != "" {
		return override, "", nil
	}
	state, err := registry.Read(instance)
	if err != nil {
		return "", "", fmt.Errorf("read instance state: %w", err)
	}
	port, ok := state.Ports["sv_ui"]
	if !ok || port == 0 {
		return "", "", fmt.Errorf(
			"instance %q has no recorded sv_ui port — the V2 transfer "+
				"registry is served behind the SV UI nginx vhost; restart "+
				"the instance so ports are captured, or pass --registry-url "+
				"with the scan app's URL explicitly", instance)
	}
	return "http://localhost:" + strconv.Itoa(port), vhost.Host(vhost.ServiceScan, instance), nil
}

func resolveRegistryToken(explicit, instance, role string) string {
	if explicit != "" {
		return explicit
	}
	tok, err := resolveLedgerToken(LedgerConn{Instance: instance, Role: role})
	if err != nil {
		return ""
	}
	return tok
}
