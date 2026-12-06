package tunnel

import (
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/internal/api/types"
)

func TestPlan_ClassifiesEveryPublishedPort(t *testing.T) {
	got := Plan(map[string]int{
		"participant_admin_alpha":  55145,
		"app_user_ui":              63301,
		"swagger_ui":               63304,
		"postgres":                 63305,
		"canton_metrics":           55143,
		"participant_json_alpha":   55146,
		"participant_ledger_alpha": 55144,
		"validator_admin_alpha":    55152,
		"sv_ui":                    63303,
		"app_provider_ui":          63302,
		"sequencer_settlement":     30001,
		"unpublished":              0,
	})
	want := []types.TunnelForward{
		{Key: "app_provider_ui", Class: ClassGateway, LocalPort: 63302, RemotePort: 63302, Required: true},
		{Key: "app_user_ui", Class: ClassGateway, LocalPort: 63301, RemotePort: 63301, Required: true},
		{Key: "sv_ui", Class: ClassGateway, LocalPort: 63303, RemotePort: 63303, Required: true},
		{Key: "swagger_ui", Class: ClassUI, LocalPort: 63304, RemotePort: 63304},
		{Key: "participant_ledger_alpha", Class: ClassLedger, LocalPort: 55144, RemotePort: 55144},
		{Key: "participant_json_alpha", Class: ClassJSONLedger, LocalPort: 55146, RemotePort: 55146},
		{Key: "participant_admin_alpha", Class: ClassAdmin, LocalPort: 55145, RemotePort: 55145},
		{Key: "validator_admin_alpha", Class: ClassValidatorAdmin, LocalPort: 55152, RemotePort: 55152},
		{Key: "canton_metrics", Class: ClassMetrics, LocalPort: 55143, RemotePort: 55143},
		{Key: "postgres", Class: ClassDatabase, LocalPort: 63305, RemotePort: 63305},
		{Key: "sequencer_settlement", Class: ClassOther, LocalPort: 30001, RemotePort: 30001},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d forwards, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("forward %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestCommand_ForwardsLoopbackToLoopback(t *testing.T) {
	forwards := Plan(map[string]int{"app_user_ui": 63301, "postgres": 63305})
	cases := []struct {
		target Target
		line   string
	}{
		{Target{}, "ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:63301:127.0.0.1:63301 -L 127.0.0.1:63305:127.0.0.1:63305 <user>@<host>"},
		{Target{Destination: "deploy@203.0.113.10", Port: 22}, "ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:63301:127.0.0.1:63301 -L 127.0.0.1:63305:127.0.0.1:63305 deploy@203.0.113.10"},
		{Target{Destination: "vps", Port: 2222, IdentityFile: "~/.ssh/id_ed25519"}, "ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:63301:127.0.0.1:63301 -L 127.0.0.1:63305:127.0.0.1:63305 -p 2222 -i ~/.ssh/id_ed25519 vps"},
		{Target{Destination: "vps", IdentityFile: "/keys/my key's"}, `ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:63301:127.0.0.1:63301 -L 127.0.0.1:63305:127.0.0.1:63305 -i '/keys/my key'\''s' vps`},
	}
	for _, tc := range cases {
		if got := Line(Command(tc.target, forwards)); got != tc.line {
			t.Errorf("Line(%+v)\n got %s\nwant %s", tc.target, got, tc.line)
		}
	}
}

func TestLines_PutsEachForwardOnItsOwnLine(t *testing.T) {
	got := Lines(Command(Target{Destination: "vps", Port: 2222}, Plan(map[string]int{"app_user_ui": 63301, "postgres": 63305})))
	want := strings.Join([]string{
		`ssh -N \`,
		`  -o ExitOnForwardFailure=yes \`,
		`  -L 127.0.0.1:63301:127.0.0.1:63301 \`,
		`  -L 127.0.0.1:63305:127.0.0.1:63305 \`,
		`  -p 2222 \`,
		`  vps`,
	}, "\n")
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestTarget_Validate(t *testing.T) {
	for _, ok := range []Target{{}, {Destination: "host"}, {Destination: "deploy@203.0.113.10", Port: 22}, {Destination: "me@[2001:db8::1]"}, {Destination: "a.b-c", IdentityFile: "~/.ssh/id"}} {
		if err := ok.Validate(); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	for _, bad := range []Target{{Destination: "-oProxyCommand=x"}, {Destination: "a b"}, {Destination: "a;b"}, {Destination: "h", Port: 70000}, {Destination: "h", IdentityFile: "-i"}, {Destination: "h", IdentityFile: "a\nb"}} {
		if bad.Validate() == nil {
			t.Errorf("%+v: want an error", bad)
		}
	}
}
