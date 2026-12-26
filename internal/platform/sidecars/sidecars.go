package sidecars

import "errors"

const (
	ObservabilityProfile = "observability"
	PrometheusProfile    = "prometheus"
	GrafanaProfile       = "grafana"
)

func Profiles() []string {
	return []string{ObservabilityProfile, PrometheusProfile, GrafanaProfile}
}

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

var (
	ErrInstanceBusy = errors.New("instance busy")
	ErrStateRead    = errors.New("read instance state")
)

type StageError struct {
	Stage error
	Err   error
}

func (e *StageError) Error() string { return e.Err.Error() }

func (e *StageError) Unwrap() []error { return []error{e.Stage, e.Err} }
