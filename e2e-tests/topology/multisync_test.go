package topology

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"

	"github.com/bitdynamics-ab/canton-devkit/internal/canton/ledger"
)

const (
	multiSyncStartup = "multi-sync-startup"
	multiSyncReady   = "multi-sync-ready"
	appSyncAlias     = "app-synchronizer"
)

var multiSyncProfiles = []string{"sv", "app-provider", "app-user", "multi-sync"}

func isOneShot(svc string) bool { return svc == multiSyncStartup || svc == multiSyncReady }

func startPhaseOne(t *testing.T, s *stack) {
	t.Helper()
	var phase1 []string
	for _, svc := range s.services() {
		if !isOneShot(svc) {
			phase1 = append(phase1, svc)
		}
	}
	start := time.Now()
	s.mustDC(20*time.Minute, append([]string{"up", "-d"}, phase1...)...)
	s.waitHealthy(25*time.Minute, "canton", "splice")
	t.Logf("phase 1 healthy after %s", time.Since(start).Round(time.Second))
	if st, err := s.state(multiSyncStartup); err == nil {
		t.Fatalf("phase 1 created %s (%s)", multiSyncStartup, st.Status)
	}
}

func startPhaseTwo(s *stack) time.Duration {
	start := time.Now()
	s.mustDC(20*time.Minute, "up", "-d", "--no-recreate", multiSyncReady)
	return time.Since(start)
}

func waitBootstrapDone(t *testing.T, s *stack, budget time.Duration) {
	t.Helper()
	waitUntil(t, budget, 5*time.Second, "multi-sync bootstrap exited 0", func() error {
		if err := s.exited0(multiSyncStartup); err != nil {
			return err
		}
		return s.exited0(multiSyncReady)
	})
}

func TestMultiSyncTwoPhaseStartAndPartyOnSecondSynchronizer(t *testing.T) {
	requireTopologyE2E(t)
	for _, tag := range spliceTags() {
		t.Run(tag, func(t *testing.T) { runMultiSync(t, tag) })
	}
}

func runMultiSync(t *testing.T, tag string) {
	s := newStack(t, stackSpec{Name: "gsync", Tag: tag, Profiles: multiSyncProfiles})
	startPhaseOne(t, s)
	cantonBefore, err := s.state("canton")
	if err != nil {
		t.Fatal(err)
	}
	spliceBefore, err := s.state("splice")
	if err != nil {
		t.Fatal(err)
	}

	t.Logf("phase 2 up returned after %s", startPhaseTwo(s).Round(time.Second))
	waitBootstrapDone(t, s, 15*time.Minute)

	cantonAfter, _ := s.state("canton")
	spliceAfter, _ := s.state("splice")
	if cantonAfter.ID != cantonBefore.ID || spliceAfter.ID != spliceBefore.ID {
		t.Errorf("phase 2 recreated canton or splice (canton %s→%s, splice %s→%s)",
			cantonBefore.ID, cantonAfter.ID, spliceBefore.ID, spliceAfter.ID)
	}

	provider := s.ledgerClient(3901)
	user := s.ledgerClient(2901)
	ids := map[string]string{}
	for _, p := range []struct {
		name   string
		prefix string
		client *ledger.Client
	}{
		{"app-provider", "app_provider_", provider},
		{"app-user", "app_user_", user},
	} {
		party, err := localPartyWithPrefix(p.client, p.prefix)
		if err != nil {
			t.Fatalf("%s operator party: %v", p.name, err)
		}
		got, err := connectedAliases(p.client, party)
		if err != nil {
			t.Fatal(err)
		}
		if err := requireAliases(got, "global", appSyncAlias); err != nil {
			t.Fatalf("%s: %v", p.name, err)
		}
		ids = got
		t.Logf("%s connected: %v", p.name, got)
	}

	runPartyOnSecondSynchronizer(t, provider, ids["global"], ids[appSyncAlias])

	s.mustDC(5*time.Minute, "up", "-d", "--force-recreate", "--no-deps", multiSyncStartup)
	waitUntil(t, 10*time.Minute, 5*time.Second, "bootstrap re-run exited", func() error {
		st, err := s.state(multiSyncStartup)
		if err != nil {
			return err
		}
		if st.Status != "exited" {
			return fmt.Errorf("status=%s", st.Status)
		}
		if st.ExitCode != "0" {
			logs, _ := s.dc(time.Minute, "logs", "--no-color", "--tail", "40", multiSyncStartup)
			t.Errorf("upstream bootstrap re-run on a bootstrapped stack exited %s:\n%s", st.ExitCode, tail(logs, 40))
		}
		return nil
	})
	provParty, _ := localPartyWithPrefix(provider, "app_provider_")
	after, err := connectedAliases(provider, provParty)
	if err != nil {
		t.Fatal(err)
	}
	if after[appSyncAlias] != ids[appSyncAlias] {
		t.Errorf("app-synchronizer id changed across bootstrap re-run: %s → %s", ids[appSyncAlias], after[appSyncAlias])
	}

	var restartable []string
	for _, svc := range s.services() {
		if !isOneShot(svc) {
			restartable = append(restartable, svc)
		}
	}
	s.mustDC(10*time.Minute, append([]string{"restart"}, restartable...)...)
	s.waitHealthy(20*time.Minute, "canton", "splice")
	s.mustDC(5*time.Minute, "up", "-d", "--force-recreate", "--no-deps", multiSyncStartup)
	waitUntil(t, 10*time.Minute, 5*time.Second, "bootstrap after restart exited 0", func() error {
		return s.exited0(multiSyncStartup)
	})
	t.Logf("restart without one-shots, then re-running phase 2, succeeded")

	settle(t)
}

func runPartyOnSecondSynchronizer(t *testing.T, c *ledger.Client, globalID, appSyncID string) {
	t.Helper()
	hint := fmt.Sprintf("gparty-%d", time.Now().Unix())
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	if _, err := c.AllocateParty(ctx, &adminv2.AllocatePartyRequest{PartyIdHint: hint + "-auto"}); err != nil {
		t.Logf("AllocateParty without synchronizer_id on a two-synchronizer participant: %v", err)
	} else {
		t.Logf("AllocateParty without synchronizer_id succeeded on a two-synchronizer participant")
	}

	first, err := c.AllocateParty(ctx, &adminv2.AllocatePartyRequest{PartyIdHint: hint, SynchronizerId: globalID})
	if err != nil {
		t.Fatalf("allocate on global: %v", err)
	}
	party := first.GetPartyDetails().GetParty()
	second, err := c.AllocateParty(ctx, &adminv2.AllocatePartyRequest{PartyIdHint: hint, SynchronizerId: appSyncID})
	if err != nil {
		t.Errorf("adding existing party %s to app-synchronizer through AllocateParty{synchronizer_id}: %v", party, err)
		if dir := resultsDir(); dir != "" {
			_ = os.WriteFile(filepath.Join(dir, "gparty-error.txt"), []byte(err.Error()), 0o644)
		}
		return
	}
	if got := second.GetPartyDetails().GetParty(); got != party {
		t.Errorf("second allocation returned a different party %s (first %s)", got, party)
	}
	waitUntil(t, 3*time.Minute, 5*time.Second, "party hosted on both synchronizers", func() error {
		got, err := connectedAliases(c, party)
		if err != nil {
			return err
		}
		return requireAliases(got, "global", appSyncAlias)
	})
	t.Logf("%s hosted on global and on app-synchronizer", party)
}
