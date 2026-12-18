package lifecycle

import (
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/uiports"
)

func TestAllocateUIPorts_AllDistinctAndBound(t *testing.T) {
	envVars := []string{"A", "B", "C"}
	got, err := AllocateUIPorts(envVars)
	if err != nil {
		t.Fatalf("AllocateUIPorts: %v", err)
	}
	if len(got) != len(envVars) {
		t.Fatalf("expected %d ports, got %d", len(envVars), len(got))
	}
	seen := map[int]bool{}
	for _, ev := range envVars {
		p, ok := got[ev]
		if !ok {
			t.Errorf("missing port for env %q", ev)
			continue
		}
		if p <= 0 || p > 65535 {
			t.Errorf("port %d for %q out of range", p, ev)
		}
		if seen[p] {
			t.Errorf("duplicate port %d", p)
		}
		seen[p] = true
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen sanity: %v", err)
		}
		_ = ln.Close()
	}
}

func TestReuseOrAllocateUIPorts_FirstRunAllocatesEphemeral(t *testing.T) {
	got, err := ReuseOrAllocateUIPorts(uiports.EnvVars(), nil)
	if err != nil {
		t.Fatalf("ReuseOrAllocateUIPorts: %v", err)
	}
	seen := map[int]bool{}
	for ev, p := range got {
		if p <= 0 || p > 65535 {
			t.Errorf("%s = %d out of range", ev, p)
		}
		if seen[p] {
			t.Errorf("duplicate port %d", p)
		}
		seen[p] = true
	}
}

func TestReuseOrAllocateUIPorts_ReusesFreePriorPorts(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	wantPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	prior := map[string]int{"app_user_ui": wantPort}
	got, err := ReuseOrAllocateUIPorts([]string{"APP_USER_UI_PORT"}, prior)
	if err != nil {
		t.Fatalf("ReuseOrAllocateUIPorts: %v", err)
	}
	if got["APP_USER_UI_PORT"] != wantPort {
		t.Errorf("APP_USER_UI_PORT: got %d want %d (reuse contract broken)",
			got["APP_USER_UI_PORT"], wantPort)
	}
}

func TestReuseOrAllocateUIPorts_ErrPortBusyOnConflict(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()
	busyPort := ln.Addr().(*net.TCPAddr).Port

	prior := map[string]int{"app_user_ui": busyPort}
	_, err = ReuseOrAllocateUIPorts([]string{"APP_USER_UI_PORT"}, prior)
	if err == nil {
		t.Fatal("expected ErrPortBusy, got nil")
	}
	if !errors.Is(err, ErrPortBusy) {
		t.Errorf("expected ErrPortBusy, got %v", err)
	}
	if want := "APP_USER_UI_PORT"; !errContains(err, want) {
		t.Errorf("expected error to mention %q, got %v", want, err)
	}
	if want := fmt.Sprintf("%d", busyPort); !errContains(err, want) {
		t.Errorf("expected error to mention busy port %d, got %v", busyPort, err)
	}
}

func TestReuseOrAllocateUIPorts_ZeroPriorIsTreatedAsMissing(t *testing.T) {
	prior := map[string]int{"app_user_ui": 0}
	got, err := ReuseOrAllocateUIPorts([]string{"APP_USER_UI_PORT"}, prior)
	if err != nil {
		t.Fatalf("ReuseOrAllocateUIPorts: %v", err)
	}
	if got["APP_USER_UI_PORT"] == 0 {
		t.Error("zero prior should not be reused; expected fresh ephemeral allocation")
	}
}

func errContains(err error, sub string) bool {
	return err != nil && contains(err.Error(), sub)
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func freeBase(t *testing.T, n int) int {
	t.Helper()
	for base := 49152; base+n <= 65535; base += 50 {
		free := true
		for i := 0; i < n; i++ {
			ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", base+i))
			if err != nil {
				free = false
				break
			}
			_ = ln.Close()
		}
		if free {
			return base
		}
	}
	t.Skip("no free consecutive port block available")
	return 0
}

func TestDeriveUIPorts_DeterministicAndSequential(t *testing.T) {
	envVars := []string{"A", "B", "C"}
	const maxAttempts = 6
	for attempt := 1; ; attempt++ {
		base := freeBase(t, len(envVars))
		got, err := DeriveUIPorts(envVars, base)
		if err != nil {
			var conflict *PortBaseConflict
			if errors.As(err, &conflict) && attempt < maxAttempts {
				continue
			}
			t.Fatalf("DeriveUIPorts: %v", err)
		}
		want := map[string]int{"A": base, "B": base + 1, "C": base + 2}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("port[%s] = %d, want %d", k, got[k], v)
			}
		}
		got2, err := DeriveUIPorts(envVars, base)
		if err != nil {
			var conflict *PortBaseConflict
			if errors.As(err, &conflict) && attempt < maxAttempts {
				continue
			}
			t.Fatalf("DeriveUIPorts (2nd): %v", err)
		}
		for k := range want {
			if got2[k] != got[k] {
				t.Errorf("non-deterministic for %s: %d vs %d", k, got2[k], got[k])
			}
		}
		return
	}
}

func TestDeriveUIPorts_RejectsBusyPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()
	busy := ln.Addr().(*net.TCPAddr).Port
	base := busy - 1
	if base < uiports.MinBase {
		t.Skipf("ephemeral port %d too low for this test", busy)
	}
	_, err = DeriveUIPorts([]string{"A", "B"}, base)
	var conflict *PortBaseConflict
	if !errors.As(err, &conflict) {
		t.Fatalf("expected *PortBaseConflict, got %v", err)
	}
	if !errContains(err, fmt.Sprintf("%d", busy)) {
		t.Errorf("conflict should name busy port %d, got %v", busy, err)
	}
}

func TestDeriveUIPorts_RejectsOutOfRange(t *testing.T) {
	if _, err := DeriveUIPorts([]string{"A"}, 80); err == nil {
		t.Error("expected range error for base 80 (< uiports.MinBase)")
	}
	if _, err := DeriveUIPorts([]string{"A", "B", "C"}, 65535); err == nil {
		t.Error("expected range error when the block overflows 65535")
	}
}
