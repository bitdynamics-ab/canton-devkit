package lifecycle

import (
	"reflect"
	"testing"
)

func TestCoreServicesFor_Known(t *testing.T) {
	got := CoreServicesFor("0.6.4")
	want := []string{"canton", "splice", "postgres", "nginx"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CoreServicesFor(0.6.4) = %v, want %v", got, want)
	}
}

func TestCoreServicesFor_Unknown(t *testing.T) {
	if got := CoreServicesFor("bogus-version-9.9.9"); got != nil {
		t.Fatalf("CoreServicesFor(bogus) = %v, want nil", got)
	}
}

func TestCoreServicesFor_VersionsAgree(t *testing.T) {
	v05 := CoreServicesFor("0.5.18")
	v06 := CoreServicesFor("0.6.4")
	if !reflect.DeepEqual(v05, v06) {
		t.Fatalf("core services drifted between majors: 0.5.18=%v 0.6.4=%v", v05, v06)
	}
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
