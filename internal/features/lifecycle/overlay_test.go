package lifecycle

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteContainerRenameOverlay(t *testing.T) {
	tmp := t.TempDir()
	path, err := WriteContainerRenameOverlay(tmp, "alice-", nil, builtinParticipants())
	if err != nil {
		t.Fatalf("WriteContainerRenameOverlay: %v", err)
	}
	if filepath.Base(path) != "containers.yaml" {
		t.Errorf("unexpected filename: %s", path)
	}

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(body)

	for _, svc := range composeContainers(builtinParticipants()) {
		want := "container_name: alice-" + svc
		if !strings.Contains(s, want) {
			t.Errorf("overlay missing %q\n---\n%s\n---", want, s)
		}
	}

	if !strings.Contains(s, "services:\n") {
		t.Errorf("overlay missing `services:` header")
	}
}

func TestWriteContainerRenameOverlay_RejectsEmptyPrefix(t *testing.T) {
	tmp := t.TempDir()
	_, err := WriteContainerRenameOverlay(tmp, "", nil, builtinParticipants())
	if err == nil {
		t.Error("expected error for empty prefix")
	}
}

func TestWriteContainerRenameOverlay_DeterministicOrder(t *testing.T) {
	a, _ := WriteContainerRenameOverlay(t.TempDir(), "alice-", nil, builtinParticipants())
	b, _ := WriteContainerRenameOverlay(t.TempDir(), "alice-", nil, builtinParticipants())

	ba, _ := os.ReadFile(a)
	bb, _ := os.ReadFile(b)
	if string(ba) != string(bb) {
		t.Errorf("overlay output is non-deterministic — needed for diff-stable inspection")
	}
}

func TestWriteLoopbackPortsOverlay(t *testing.T) {
	tmp := t.TempDir()
	path, err := WriteLoopbackPortsOverlay(tmp, builtinParticipants(), "127.0.0.1")
	if err != nil {
		t.Fatalf("WriteLoopbackPortsOverlay: %v", err)
	}
	if filepath.Base(path) != "loopback-ports.yaml" {
		t.Errorf("unexpected filename: %s", path)
	}

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(body)

	if !strings.Contains(s, "services:\n") {
		t.Errorf("overlay missing `services:` header")
	}

	for _, svc := range loopbackPortTable(builtinParticipants()) {
		svcHeader := "  " + svc.Name + ":\n"
		if !strings.Contains(s, svcHeader) {
			t.Errorf("overlay missing service %q\n---\n%s\n---", svc.Name, s)
		}
		for _, p := range svc.Ports {
			want := fmt.Sprintf("127.0.0.1:%s:%s", p.HostExpr, p.ContainerExpr)
			if !strings.Contains(s, want) {
				t.Errorf("overlay missing port binding %q\n---\n%s\n---", want, s)
			}
		}
	}

	if !strings.Contains(s, "ports: !override") {
		t.Errorf("overlay must use `ports: !override` to replace upstream port lists\n---\n%s\n---", s)
	}

	if strings.Contains(s, "0.0.0.0") {
		t.Errorf("overlay must not contain 0.0.0.0\n---\n%s\n---", s)
	}
}

func TestWriteLoopbackPortsOverlay_NginxUsesEnvBackedContainerPorts(t *testing.T) {
	path, err := WriteLoopbackPortsOverlay(t.TempDir(), builtinParticipants(), "127.0.0.1")
	if err != nil {
		t.Fatalf("WriteLoopbackPortsOverlay: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(body)

	for _, env := range []string{"APP_USER_UI_PORT", "APP_PROVIDER_UI_PORT", "SV_UI_PORT"} {
		want := fmt.Sprintf("127.0.0.1:${%s}:${%s}", env, env)
		if !strings.Contains(s, want) {
			t.Errorf("nginx UI binding must keep host and container ports aligned; missing %q\n---\n%s\n---", want, s)
		}
	}
	for _, stale := range []string{
		"127.0.0.1:${APP_USER_UI_PORT}:2000",
		"127.0.0.1:${APP_PROVIDER_UI_PORT}:3000",
		"127.0.0.1:${SV_UI_PORT}:4000",
	} {
		if strings.Contains(s, stale) {
			t.Errorf("nginx UI binding still contains stale fixed container port %q\n---\n%s\n---", stale, s)
		}
	}
}

func TestWriteLoopbackPortsOverlay_DeterministicOrder(t *testing.T) {
	a, _ := WriteLoopbackPortsOverlay(t.TempDir(), builtinParticipants(), "127.0.0.1")
	b, _ := WriteLoopbackPortsOverlay(t.TempDir(), builtinParticipants(), "127.0.0.1")

	ba, _ := os.ReadFile(a)
	bb, _ := os.ReadFile(b)
	if string(ba) != string(bb) {
		t.Errorf("overlay output is non-deterministic — needed for diff-stable inspection")
	}
}

func TestWriteLoopbackPortsOverlay_CoversAllCantonPorts(t *testing.T) {
	path, err := WriteLoopbackPortsOverlay(t.TempDir(), builtinParticipants(), "127.0.0.1")
	if err != nil {
		t.Fatalf("WriteLoopbackPortsOverlay: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(body)
	for key, port := range cantonParticipantPorts(builtinParticipants()) {
		want := fmt.Sprintf("127.0.0.1:0:%d", port)
		if !strings.Contains(s, want) {
			t.Errorf("overlay missing canton port %d (key %q)", port, key)
		}
	}
}

func TestWriteLoopbackPortsOverlay_CoversAllSplicePorts(t *testing.T) {
	path, err := WriteLoopbackPortsOverlay(t.TempDir(), builtinParticipants(), "127.0.0.1")
	if err != nil {
		t.Fatalf("WriteLoopbackPortsOverlay: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(body)
	for _, port := range []int{2903, 3903, 4903} {
		want := fmt.Sprintf("127.0.0.1:0:%d", port)
		if !strings.Contains(s, want) {
			t.Errorf("overlay missing splice port %d", port)
		}
	}
}

func TestWriteContainerRenameOverlay_RelaxesNginxSpliceDep(t *testing.T) {
	path, err := WriteContainerRenameOverlay(t.TempDir(), "alice-", nil, builtinParticipants())
	if err != nil {
		t.Fatalf("WriteContainerRenameOverlay: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)

	for _, want := range []string{
		"  nginx:",
		"    depends_on:",
		"      splice:",
		"        condition: service_started",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("overlay missing %q\n---\n%s", want, src)
		}
	}

	if strings.Contains(src, "        condition: service_healthy") {
		t.Errorf("overlay still has service_healthy condition; the relaxation didn't take\n%s", src)
	}
}

func TestWriteNginxVhostOverlay(t *testing.T) {
	tmp := t.TempDir()
	const instance = "localnet-2"
	path, err := WriteNginxVhostOverlay(tmp, instance, builtinParticipants(), nil)
	if err != nil {
		t.Fatalf("WriteNginxVhostOverlay: %v", err)
	}
	if filepath.Base(path) != "nginx-vhosts.yaml" {
		t.Errorf("unexpected filename: %s", path)
	}

	walletVarByConf := map[string]string{
		"app-provider.conf": "${VHOST_WALLET_APP_PROVIDER}",
		"app-user.conf":     "${VHOST_WALLET_APP_USER}",
		"sv.conf":           "${VHOST_WALLET_SV}",
	}
	for name, walletVar := range walletVarByConf {
		confPath := filepath.Join(tmp, "nginx", name)
		body, rerr := os.ReadFile(confPath)
		if rerr != nil {
			t.Fatalf("missing materialized %s: %v", name, rerr)
		}
		s := string(body)
		if !strings.Contains(s, "server_name "+walletVar+";") {
			t.Errorf("%s: wallet block missing %s server_name\n---\n%s", name, walletVar, s)
		}
		for _, line := range strings.Split(s, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			if strings.Contains(trimmed, "wallet.localhost") {
				t.Errorf("%s: flat wallet.localhost still present in a directive: %q", name, trimmed)
			}
		}
	}

	svBody, err := os.ReadFile(filepath.Join(tmp, "nginx", "sv.conf"))
	if err != nil {
		t.Fatal(err)
	}
	sawCatchAll := false
	for _, line := range strings.Split(string(svBody), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if trimmed == "server_name _;" {
			sawCatchAll = true
		}
	}
	if !sawCatchAll {
		t.Errorf("sv.conf missing the `server_name _;` catch-all directive\n%s", svBody)
	}

	tuning, err := os.ReadFile(filepath.Join(tmp, "nginx", "00-devkit-tuning.conf"))
	if err != nil {
		t.Fatalf("missing materialized tuning conf: %v", err)
	}
	if !strings.Contains(string(tuning), "server_names_hash_bucket_size 128;") {
		t.Errorf("tuning conf missing bucket-size directive\n%s", tuning)
	}

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(body)
	for _, want := range []string{
		"  nginx:",
		"    environment:",
		`      VHOST_WALLET_APP_USER: "wallet.app-user.localnet-2.localhost"`,
		`      VHOST_WALLET_APP_PROVIDER: "wallet.app-provider.localnet-2.localhost"`,
		`      VHOST_WALLET_SV: "wallet.sv.localnet-2.localhost"`,
		`      VHOST_ANS_APP_USER: "ans.app-user.localnet-2.localhost"`,
		`      VHOST_ANS_APP_PROVIDER: "ans.app-provider.localnet-2.localhost"`,
		`      VHOST_JSON_LEDGER_APP_USER: "json-ledger-api.app-user.localnet-2.localhost"`,
		`      VHOST_JSON_LEDGER_APP_PROVIDER: "json-ledger-api.app-provider.localnet-2.localhost"`,
		`      VHOST_GRPC_LEDGER_APP_USER: "grpc-ledger-api.app-user.localnet-2.localhost"`,
		`      VHOST_GRPC_LEDGER_APP_PROVIDER: "grpc-ledger-api.app-provider.localnet-2.localhost"`,
		`      VHOST_JSON_LEDGER_SV: "json-ledger-api.sv.localnet-2.localhost"`,
		`      VHOST_GRPC_LEDGER_SV: "grpc-ledger-api.sv.localnet-2.localhost"`,
		`      VHOST_SCAN: "scan.localnet-2.localhost"`,
		`      VHOST_SV: "sv.localnet-2.localhost"`,
		"    volumes: !override",
		filepath.ToSlash(filepath.Join(tmp, "nginx")) + "/app-provider.conf:/etc/nginx/templates/app-provider.c${APP_PROVIDER_PROFILE}f.template",
		filepath.ToSlash(filepath.Join(tmp, "nginx")) + "/app-user.conf:/etc/nginx/templates/app-user.c${APP_USER_PROFILE}f.template",
		filepath.ToSlash(filepath.Join(tmp, "nginx")) + "/sv.conf:/etc/nginx/templates/sv.c${SV_PROFILE}f.template",
		filepath.ToSlash(filepath.Join(tmp, "nginx")) + "/sv.ledger.conf:/etc/nginx/templates/sv.ledger.c${SV_PROFILE}f.template",
		filepath.ToSlash(filepath.Join(tmp, "nginx")) + "/00-devkit-tuning.conf:/etc/nginx/conf.d/00-devkit-tuning.conf",
		"${LOCALNET_DIR}/conf/nginx/nginx.conf:/etc/nginx/nginx.conf",
		"${LOCALNET_DIR}/conf/nginx/swagger-ui:/etc/nginx/includes",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("overlay missing %q\n---\n%s", want, s)
		}
	}
}

func TestWriteNginxVhostOverlay_SVLedgerRoutes(t *testing.T) {
	tmp := t.TempDir()
	if _, err := WriteNginxVhostOverlay(tmp, "localnet-2", builtinParticipants(), nil); err != nil {
		t.Fatal(err)
	}
	conf, err := os.ReadFile(filepath.Join(tmp, "nginx", "sv.ledger.conf"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"listen ${SV_UI_PORT};",
		"server_name ${VHOST_JSON_LEDGER_SV};",
		"proxy_pass http://canton:4${PARTICIPANT_JSON_API_PORT_SUFFIX};",
		"listen ${SV_UI_PORT} http2;",
		"server_name ${VHOST_GRPC_LEDGER_SV};",
		"grpc_pass grpc://canton:4${PARTICIPANT_LEDGER_API_PORT_SUFFIX};",
	} {
		if !strings.Contains(string(conf), want) {
			t.Errorf("sv.ledger.conf missing %q", want)
		}
	}
}

func TestWriteNginxVhostOverlay_JSONLedgerVhostsAnswerCORSPreflight(t *testing.T) {
	tmp := t.TempDir()
	nginxDir := filepath.Join(tmp, "nginx")
	if err := os.MkdirAll(nginxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cors := filepath.Join(nginxDir, "cors-headers.conf")
	if err := os.WriteFile(cors, []byte("written by an older devkit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path, err := WriteNginxVhostOverlay(tmp, "localnet-2", builtinParticipants(), nil)
	if err != nil {
		t.Fatal(err)
	}

	overlay, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dirMount := strings.Index(string(overlay), ":/etc/nginx/includes\n")
	fileMount := strings.Index(string(overlay), filepath.ToSlash(cors)+":/etc/nginx/includes/cors-headers.conf\n")
	if dirMount < 0 || fileMount < dirMount {
		t.Errorf("cors-headers.conf must be mounted over the upstream includes\n%s", overlay)
	}

	body, err := os.ReadFile(cors)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Access-Control-Allow-Origin * always;",
		`Access-Control-Allow-Headers "Authorization, *" always;`,
		"if ($request_method = OPTIONS)",
		"return 204;",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("cors-headers.conf missing %q\n%s", want, body)
		}
	}

	for name, server := range map[string]string{
		"app-user.conf":     "${VHOST_JSON_LEDGER_APP_USER}",
		"app-provider.conf": "${VHOST_JSON_LEDGER_APP_PROVIDER}",
		"sv.ledger.conf":    "${VHOST_JSON_LEDGER_SV}",
	} {
		conf, err := os.ReadFile(filepath.Join(nginxDir, name))
		if err != nil {
			t.Fatal(err)
		}
		_, block, found := strings.Cut(string(conf), "server_name "+server+";")
		block, _, _ = strings.Cut(block, "\nserver {")
		if !found || !strings.Contains(block, "include /etc/nginx/includes/cors-headers.conf;") {
			t.Errorf("%s: %s does not include cors-headers.conf", name, server)
		}
	}
}

func TestWriteNginxVhostOverlay_RejectsEmptyDataDir(t *testing.T) {
	if _, err := WriteNginxVhostOverlay("", "localnet-2", builtinParticipants(), nil); err == nil {
		t.Error("expected error for empty dataDir")
	}
}

func TestWriteNginxVhostOverlay_RejectsEmptyInstanceName(t *testing.T) {
	if _, err := WriteNginxVhostOverlay(t.TempDir(), "", builtinParticipants(), nil); err == nil {
		t.Error("expected error for empty instanceName")
	}
}

func TestWriteNginxVhostOverlay_PreservesOperatorEdits(t *testing.T) {
	tmp := t.TempDir()
	if _, err := WriteNginxVhostOverlay(tmp, "localnet-2", builtinParticipants(), nil); err != nil {
		t.Fatalf("first write: %v", err)
	}
	edited := filepath.Join(tmp, "nginx", "sv.conf")
	custom := []byte("# operator edit\n")
	if err := os.WriteFile(edited, custom, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteNginxVhostOverlay(tmp, "localnet-2", builtinParticipants(), nil); err != nil {
		t.Fatalf("second write: %v", err)
	}
	got, err := os.ReadFile(edited)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(custom) {
		t.Errorf("operator edit clobbered: got %q", got)
	}
}

func TestWriteContainerRenameOverlay_LabelsEveryService(t *testing.T) {
	path, err := WriteContainerRenameOverlay(t.TempDir(), "alice-", composeLabels("alice", "sha256:abc"), builtinParticipants())
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "    labels:\n" +
		"      io.canton-devkit.fingerprint: \"sha256:abc\"\n" +
		"      io.canton-devkit.instance: \"alice\"\n" +
		"      io.canton-devkit.schema: \"2\"\n"
	if got := strings.Count(string(body), want); got != len(composeContainers(builtinParticipants())) {
		t.Errorf("label block appears %d times, want once per service (%d)\n%s", got, len(composeContainers(builtinParticipants())), body)
	}
}
