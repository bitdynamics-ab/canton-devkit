package vhost

const (
	ServiceWallet     = "wallet"
	ServiceANS        = "ans"
	ServiceScan       = "scan"
	ServiceSV         = "sv"
	ServiceJSONLedger = "json-ledger-api"
	ServiceGRPCLedger = "grpc-ledger-api"
)

var LedgerRoles = []string{"app-user", "app-provider"}

func Host(service, instance string) string {
	return service + "." + instance + ".localhost"
}

func RoleHost(service, role, instance string) string {
	return service + "." + role + "." + instance + ".localhost"
}
