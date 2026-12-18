package localnet

import (
	"reflect"
	"testing"
)

// TestCoreServicesFor_Known pins the core-services resolver against a
// known version from the curated catalogue. The reconciler relies on the
// returned slice to distinguish "core stack missing" (failed) from
// "core stack running but degraded" (partial); if the resolver
// silently returns nil for a curated tag, evalStatus skips the check
// and the zombie-sidecar regression returns.
func TestCoreServicesFor_Known(t *testing.T) {
	got := CoreServicesFor("0.6.4")
	want := []string{"canton", "splice", "postgres", "nginx"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CoreServicesFor(0.6.4) = %v, want %v", got, want)
	}
}

// TestCoreServicesFor_Unknown pins the back-compat contract: an
// unresolvable splice_version (renamed tag, removed entry, garbage
// input) must yield nil so evalStatus skips the core-services check
// rather than collapsing a perfectly healthy instance to `failed`.
func TestCoreServicesFor_Unknown(t *testing.T) {
	if got := CoreServicesFor("bogus-version-9.9.9"); got != nil {
		t.Fatalf("CoreServicesFor(bogus) = %v, want nil", got)
	}
}

// TestCoreServicesFor_VersionsAgree pins the hoist: 0.5.x through 0.12.x
// adapters all delegate to splice.CoreServices, so any drift between
// majors is impossible by construction. If a future major needs a
// different list, this test should be updated together with that
// adapter — not deleted.
func TestCoreServicesFor_VersionsAgree(t *testing.T) {
	v05 := CoreServicesFor("0.5.18")
	v06 := CoreServicesFor("0.6.4")
	if !reflect.DeepEqual(v05, v06) {
		t.Fatalf("core services drifted between majors: 0.5.18=%v 0.6.4=%v", v05, v06)
	}
	// 0.7.x–0.12.x reuse the 0.6.x adapter (identical compose interface),
	// so their core-services list must match too.
	v07 := CoreServicesFor("0.7.5")
	v08 := CoreServicesFor("0.8.1")
	v09 := CoreServicesFor("0.9.0")
	v10 := CoreServicesFor("0.10.0")
	v11 := CoreServicesFor("0.11.0")
	v12 := CoreServicesFor("0.12.0")
	if !reflect.DeepEqual(v06, v07) {
		t.Fatalf("core services drifted between majors: 0.6.4=%v 0.7.5=%v", v06, v07)
	}
	if !reflect.DeepEqual(v06, v08) {
		t.Fatalf("core services drifted between majors: 0.6.4=%v 0.8.1=%v", v06, v08)
	}
	if !reflect.DeepEqual(v06, v09) {
		t.Fatalf("core services drifted between majors: 0.6.4=%v 0.9.0=%v", v06, v09)
	}
	if !reflect.DeepEqual(v06, v10) {
		t.Fatalf("core services drifted between majors: 0.6.4=%v 0.10.0=%v", v06, v10)
	}
	if !reflect.DeepEqual(v06, v11) {
		t.Fatalf("core services drifted between majors: 0.6.4=%v 0.11.0=%v", v06, v11)
	}
	if !reflect.DeepEqual(v06, v12) {
		t.Fatalf("core services drifted between majors: 0.6.4=%v 0.12.0=%v", v06, v12)
	}
}
