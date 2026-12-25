package lifecycle

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitdynamics-ab/canton-devkit/assets"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

func TestOverlays_BuiltinTopologyMatchesGolden(t *testing.T) {
	dir := t.TempDir()
	ps := builtinParticipants()
	bindIP, err := hostBindIP(&registry.HostBinding{Mode: registry.HostBindingLoopback})
	if err != nil {
		t.Fatal(err)
	}
	containers, err := WriteContainerRenameOverlay(dir, "demo-", composeLabels("demo", "sha256:fixture"), ps)
	if err != nil {
		t.Fatal(err)
	}
	loopback, err := WriteLoopbackPortsOverlay(dir, ps, bindIP)
	if err != nil {
		t.Fatal(err)
	}
	nginx, err := WriteNginxVhostOverlay(dir, "demo", ps, nil)
	if err != nil {
		t.Fatal(err)
	}

	for name, path := range map[string]string{
		"containers.yaml":     containers,
		"loopback-ports.yaml": loopback,
		"nginx-vhosts.yaml":   nginx,
	} {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		got := []byte(strings.ReplaceAll(string(body), filepath.ToSlash(dir), "<DATA_DIR>"))
		golden := filepath.Join("testdata", "golden", "overlay", name)
		if os.Getenv("DEVKIT_UPDATE_GOLDEN") == "1" {
			if err := os.WriteFile(golden, got, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s drifted from %s (regenerate with DEVKIT_UPDATE_GOLDEN=1)\n--- got ---\n%s\n--- want ---\n%s", name, golden, got, want)
		}
	}

	for _, name := range []string{"app-provider.conf", "app-user.conf", "sv.conf", "sv.ledger.conf"} {
		got, err := os.ReadFile(filepath.Join(dir, "nginx", name))
		if err != nil {
			t.Fatal(err)
		}
		want, err := fs.ReadFile(assets.FS, "nginx/"+name)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("nginx/%s differs from the embedded asset", name)
		}
	}
}

func generatedParticipant() registry.Participant {
	return registry.Participant{
		Name: "alpha",
		Kind: registry.ParticipantKindValidator,
		InternalPorts: map[string]int{
			registry.PortLedger: 5101, registry.PortAdmin: 5102, registry.PortJSON: 5175, registry.PortValidatorAdmin: 5103,
		},
		UIPortKey: "alpha_ui",
	}
}

func TestOverlays_FollowTheTopology(t *testing.T) {
	dir := t.TempDir()
	ps := append(builtinParticipants(), generatedParticipant())

	containers, err := WriteContainerRenameOverlay(dir, "demo-", nil, ps)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(containers)
	if strings.Contains(string(body), "web-ui-alpha") {
		t.Errorf("a participant without UIs must not get UI containers:\n%s", body)
	}

	loopback, err := WriteLoopbackPortsOverlay(dir, ps, "0.0.0.0")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = os.ReadFile(loopback)
	for _, want := range []string{
		`"0.0.0.0:0:5101"`, `"0.0.0.0:0:5102"`, `"0.0.0.0:0:5175"`, `"0.0.0.0:0:5103"`,
		`"0.0.0.0:${ALPHA_UI_PORT}:${ALPHA_UI_PORT}"`, `"0.0.0.0:${DB_PORT}:5432"`,
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("loopback overlay missing %s:\n%s", want, body)
		}
	}
	if strings.Contains(string(body), "127.0.0.1") {
		t.Errorf("bind IP not applied everywhere:\n%s", body)
	}

	if _, err := WriteNginxVhostOverlay(dir, "demo", ps, nil); err != nil {
		t.Errorf("a participant without a wallet UI needs no nginx config: %v", err)
	}
	withUI := generatedParticipant()
	withUI.HasWalletUI = true
	_, err = WriteNginxVhostOverlay(dir, "demo", append(builtinParticipants(), withUI), nil)
	if err == nil || !strings.Contains(err.Error(), `"alpha"`) {
		t.Errorf("err = %v, want a refusal naming alpha", err)
	}
}

func TestHostBindIP(t *testing.T) {
	cases := []struct {
		in      *registry.HostBinding
		want    string
		wantErr bool
	}{
		{nil, "127.0.0.1", false},
		{&registry.HostBinding{Mode: registry.HostBindingLoopback}, "127.0.0.1", false},
		{&registry.HostBinding{}, "127.0.0.1", false},
		{&registry.HostBinding{Mode: registry.HostBindingAll}, "0.0.0.0", false},
		{&registry.HostBinding{Mode: registry.HostBindingIP, IP: "10.0.0.5"}, "10.0.0.5", false},
		{&registry.HostBinding{Mode: registry.HostBindingIP, IP: "not-an-ip"}, "", true},
		{&registry.HostBinding{Mode: "public"}, "", true},
	}
	for _, c := range cases {
		got, err := hostBindIP(c.in)
		if got != c.want || (err != nil) != c.wantErr {
			t.Errorf("hostBindIP(%+v) = %q, %v; want %q, err=%v", c.in, got, err, c.want, c.wantErr)
		}
	}
}

func TestWalletVHostForKey_FollowsTheParticipants(t *testing.T) {
	ps := builtinParticipants()
	if got := walletVHostForKey("app_user_ui", "demo", ps); got != "wallet.app-user.demo.localhost" {
		t.Errorf("app_user_ui = %q", got)
	}
	if got := walletVHostForKey("swagger_ui", "demo", ps); got != "" {
		t.Errorf("swagger_ui = %q, want none", got)
	}
	if got := walletVHostForKey("alpha_ui", "demo", append(ps, generatedParticipant())); got != "" {
		t.Errorf("alpha_ui = %q, want none: alpha has no wallet UI", got)
	}
}
