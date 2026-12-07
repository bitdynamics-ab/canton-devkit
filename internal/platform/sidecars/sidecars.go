package sidecars

type State struct {
	Prometheus     bool
	Grafana        bool
	PrometheusPort int
	GrafanaPort    int
	Shared         bool
}

type Result struct {
	Prometheus     bool
	Grafana        bool
	PrometheusPort int
	GrafanaPort    int
	Warning        string
}
