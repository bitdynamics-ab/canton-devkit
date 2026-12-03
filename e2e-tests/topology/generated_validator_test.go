package topology

import (
	"context"
	"strings"
	"testing"
	"time"
)

var rolesOff = map[string]string{"APP_PROVIDER_PROFILE": "off", "APP_USER_PROFILE": "off"}

func TestGeneratedValidatorWithUpstreamRolesOff(t *testing.T) {
	requireTopologyE2E(t)
	for _, tag := range spliceTags() {
		t.Run(tag, func(t *testing.T) {
			bootGeneratedValidators(t, "g0", tag, genValidators("alice"), true)
		})
	}
}

func bootGeneratedValidators(t *testing.T, name, tag string, vals []genValidator, checkRestart bool) *stack {
	t.Helper()
	alpha := []string{"sv"}
	for _, v := range vals {
		alpha = append(alpha, v.Name)
	}
	spec := stackSpec{Name: name, Tag: tag, Profiles: []string{"sv"}, Env: rolesOff, AlphaParticipants: alpha}
	if len(vals) > 0 {
		spec.Overlays = []string{writeValidatorFixture(t, majorOf(t, tag), vals)}
	}
	s := newStack(t, spec)

	svcs := s.services()
	for _, absent := range []string{"wallet-web-ui-app-provider", "wallet-web-ui-app-user", "ans-web-ui-app-provider", "ans-web-ui-app-user"} {
		for _, svc := range svcs {
			if svc == absent {
				t.Errorf("service %s is active with the app roles off", absent)
			}
		}
	}
	if len(vals) > 0 {
		cfg := string(s.mustDC(time.Minute, "config"))
		for _, want := range []string{"ADDITIONAL_CONFIG_DEVKIT_TOPOLOGY", "/app/devkit/topology.conf"} {
			if !strings.Contains(cfg, want) {
				t.Fatalf("merged compose config lacks %q", want)
			}
		}
	}

	start := time.Now()
	s.mustDC(20*time.Minute, "up", "-d")
	s.waitHealthy(25*time.Minute, "canton", "splice")
	t.Logf("canton and splice healthy after %s", time.Since(start).Round(time.Second))

	for _, prefix := range []int{2, 3} {
		if err := s.participantReady(prefix*1000+900, prefix*1000+961); err == nil {
			t.Errorf("upstream participant %dxxx is serving with its role off", prefix)
		}
	}

	for _, v := range vals {
		v := v
		waitUntil(t, 5*time.Minute, 5*time.Second, v.Name+" participant ready", func() error {
			return s.participantReady(v.Port(0), v.Port(61))
		})
		waitUntil(t, 15*time.Minute, 10*time.Second, v.Name+" validator ready", func() error {
			return s.validatorReady(v.Port(3))
		})
		for _, db := range []string{v.ParticipantDB(), v.ValidatorDB()} {
			if err := s.databaseExists(db); err != nil {
				t.Error(err)
			}
		}
		c := s.ledgerClient(v.Port(1))
		var party string
		waitUntil(t, 5*time.Minute, 5*time.Second, v.Name+" operator party", func() error {
			p, err := localPartyWithPrefix(c, v.PartyHintPrefix()+"_")
			party = p
			return err
		})
		waitUntil(t, 3*time.Minute, 5*time.Second, v.Name+" connected to global", func() error {
			got, err := connectedAliases(c, party)
			if err != nil {
				return err
			}
			return requireAliases(got, "global")
		})
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		pid, err := c.GetParticipantId(ctx)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: participant %s, operator party %s", v.Name, pid.GetParticipantId(), party)
	}

	if checkRestart && len(vals) > 0 {
		s.mustDC(5*time.Minute, "restart", "canton", "splice")
		s.waitHealthy(20*time.Minute, "canton", "splice")
		for _, v := range vals {
			v := v
			waitUntil(t, 10*time.Minute, 10*time.Second, v.Name+" validator ready after restart", func() error {
				return s.validatorReady(v.Port(3))
			})
		}
		for _, svc := range []string{"canton", "splice"} {
			out, err := s.dc(time.Minute, "exec", "-T", svc, "grep", "-c", "/app/devkit/topology.conf", "/app/additional-config.conf")
			if err != nil {
				t.Fatalf("%s: count topology includes: %v", svc, err)
			}
			if n := strings.TrimSpace(string(out)); n == "0" || n == "1" {
				t.Fatalf("%s: additional-config.conf has %s topology include(s) after restart; the restart did not exercise the duplicate append", svc, n)
			}
		}
		t.Logf("restart of canton and splice kept the generated nodes working with the topology include applied twice")
	}

	settle(t)
	return s
}

func settle(t *testing.T) {
	t.Helper()
	if resultsDir() == "" {
		return
	}
	time.Sleep(3 * time.Minute)
}
