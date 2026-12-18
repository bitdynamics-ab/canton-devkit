package buildinfo

import "sync/atomic"

const devVersion = "dev"

var version atomic.Pointer[string]

func SetVersion(v string) { version.Store(&v) }

func Version() string {
	if v := version.Load(); v != nil && *v != "" {
		return *v
	}
	return devVersion
}
