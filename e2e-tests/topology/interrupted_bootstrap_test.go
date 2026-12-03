package topology

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

var interruptOffsets = []time.Duration{6 * time.Second, 12 * time.Second, 14 * time.Second, 16 * time.Second, 18 * time.Second}

func TestMultiSyncInterruptedBootstrapRecovers(t *testing.T) {
	requireTopologyE2E(t)
	tag := memTag()
	interrupted := 0
	for _, offset := range interruptOffsets {
		offset := offset
		t.Run(offset.String(), func(t *testing.T) {
			if interruptAndRecover(t, tag, offset) {
				interrupted++
			}
		})
	}
	if interrupted == 0 {
		t.Fatalf("no offset in %v interrupted a running bootstrap", interruptOffsets)
	}
}

func interruptAndRecover(t *testing.T, tag string, offset time.Duration) bool {
	name := "gint" + strings.TrimSuffix(offset.String(), "s")
	s := newStack(t, stackSpec{Name: name, Tag: tag, Profiles: multiSyncProfiles})
	startPhaseOne(t, s)

	provider := s.ledgerClient(3901)
	party, err := localPartyWithPrefix(provider, "app_provider_")
	if err != nil {
		t.Fatal(err)
	}

	s.mustDC(5*time.Minute, "up", "-d", "--no-recreate", "--no-deps", multiSyncStartup)
	start := time.Now()
	for time.Since(start) < offset {
		time.Sleep(250 * time.Millisecond)
	}
	if out, err := s.dc(time.Minute, "kill", multiSyncStartup); err != nil {
		st, stErr := s.state(multiSyncStartup)
		if stErr == nil && st.Status == "exited" {
			t.Logf("bootstrap already finished (exit %s) at %s; nothing to interrupt", st.ExitCode, offset)
			return false
		}
		t.Fatalf("docker compose kill %s: %v\n%s", multiSyncStartup, err, tail(out, 20))
	}
	atKill, err := connectedAliases(provider, party)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("killed bootstrap at %s; app-provider connected to %v", time.Since(start).Round(100*time.Millisecond), atKill)

	s.mustDC(5*time.Minute, "up", "-d", "--force-recreate", "--no-deps", multiSyncStartup)
	waitUntil(t, 10*time.Minute, 5*time.Second, "bootstrap re-run after interruption", func() error {
		st, err := s.state(multiSyncStartup)
		if err != nil {
			return err
		}
		if st.Status != "exited" {
			return fmt.Errorf("status=%s", st.Status)
		}
		if st.ExitCode != "0" {
			logs, _ := s.dc(time.Minute, "logs", "--no-color", "--tail", "60", multiSyncStartup)
			t.Fatalf("bootstrap re-run after interruption exited %s:\n%s", st.ExitCode, tail(logs, 60))
		}
		return nil
	})
	got, err := connectedAliases(provider, party)
	if err != nil {
		t.Fatal(err)
	}
	if err := requireAliases(got, "global", appSyncAlias); err != nil {
		t.Fatal(err)
	}
	if id, ok := atKill[appSyncAlias]; ok && got[appSyncAlias] != id {
		t.Errorf("re-run replaced the app-synchronizer initialised before the interruption: %s → %s", id, got[appSyncAlias])
	}
	t.Logf("recovered after interruption: %v", got)
	return true
}
