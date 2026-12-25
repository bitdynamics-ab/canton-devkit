package invocation

import "sync/atomic"

var viaDPM atomic.Bool

func SetViaDPM(v bool) { viaDPM.Store(v) }

func ViaDPM() bool { return viaDPM.Load() }

func Name() string {
	if ViaDPM() {
		return "dpm"
	}
	return "canton-devkit"
}
