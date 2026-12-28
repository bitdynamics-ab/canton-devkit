package lifecycle

import (
	"fmt"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/vhost"
)

func endpointURL(key, defaultScheme, instance string, ports map[string]int, ps []registry.Participant) (scheme, url string) {
	scheme, host, port := defaultScheme, "localhost", ports[key]
	if vh := walletVHostForKey(key, instance, ps); vh != "" {
		host = vh
	} else if key == "swagger_ui" {
		host = vhost.Host(vhost.ServiceSwagger, instance)
	} else if service, ledgerScheme, role, ok := ledgerEndpoint(key); ok {
		if gatewayPort := gatewayPortForRole(role, ports, ps); gatewayPort > 0 {
			scheme, host, port = ledgerScheme, vhost.RoleHost(service, role, instance), gatewayPort
		}
	}
	return scheme, fmt.Sprintf("%s://%s:%d", scheme, host, port)
}

func ledgerEndpoint(key string) (service, scheme, role string, ok bool) {
	if role, ok := strings.CutPrefix(key, "participant_json_"); ok {
		return vhost.ServiceJSONLedger, "http", role, true
	}
	if role, ok := strings.CutPrefix(key, "participant_ledger_"); ok {
		return vhost.ServiceGRPCLedger, "grpc", role, true
	}
	return "", "", "", false
}

func gatewayPortForRole(role string, ports map[string]int, ps []registry.Participant) int {
	for _, p := range ps {
		if p.Name == role {
			return ports[participants.GatewayPortKey(p)]
		}
	}
	return 0
}
