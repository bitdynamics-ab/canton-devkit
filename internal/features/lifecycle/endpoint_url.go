package lifecycle

import (
	"fmt"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/vhost"
)

func endpointURL(key, defaultScheme, instance string, ports map[string]int) (scheme, url string) {
	scheme, host, port := defaultScheme, "localhost", ports[key]
	if vh := walletVHostForKey(key, instance); vh != "" {
		host = vh
	} else if key == "swagger_ui" {
		host = vhost.Host(vhost.ServiceSwagger, instance)
	} else if service, ledgerScheme, role, ok := ledgerEndpoint(key); ok {
		if gatewayPort := gatewayPortForRole(role, ports); gatewayPort > 0 {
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

func gatewayPortForRole(role string, ports map[string]int) int {
	for key, r := range walletUIRoleByKey {
		if r == role {
			return ports[key]
		}
	}
	return 0
}
