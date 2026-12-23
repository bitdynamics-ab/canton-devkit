package dar

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	adminproto "github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin/proto"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var packageID = strings.Repeat("a", 64)

type connectedParticipant struct {
	adminproto.UnimplementedPackageServiceServer
	lapiv2.UnimplementedStateServiceServer
	adminv2.UnimplementedPartyManagementServiceServer

	synchronizers []string
	port          int

	mu    sync.Mutex
	calls []string
}

func (p *connectedParticipant) GetParticipantId(context.Context, *adminv2.GetParticipantIdRequest) (*adminv2.GetParticipantIdResponse, error) {
	return &adminv2.GetParticipantIdResponse{ParticipantId: "participant::1"}, nil
}

func (p *connectedParticipant) GetConnectedSynchronizers(context.Context, *lapiv2.GetConnectedSynchronizersRequest) (*lapiv2.GetConnectedSynchronizersResponse, error) {
	resp := &lapiv2.GetConnectedSynchronizersResponse{}
	for _, alias := range p.synchronizers {
		resp.ConnectedSynchronizers = append(resp.ConnectedSynchronizers,
			&lapiv2.GetConnectedSynchronizersResponse_ConnectedSynchronizer{SynchronizerAlias: alias, SynchronizerId: alias + "::1"})
	}
	return resp, nil
}

func (p *connectedParticipant) answer(call, synchronizerID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, call+"@"+synchronizerID)
	if synchronizerID == "" && len(p.synchronizers) > 1 {
		return status.Error(codes.FailedPrecondition, "PACKAGE_SERVICE_CANNOT_AUTODETECT_SYNCHRONIZER(9,0): the request names no synchronizer")
	}
	return nil
}

func (p *connectedParticipant) UploadDar(_ context.Context, req *adminproto.UploadDarRequest) (*adminproto.UploadDarResponse, error) {
	return &adminproto.UploadDarResponse{DarIds: []string{packageID}}, p.answer("upload", req.GetSynchronizerId())
}

func (p *connectedParticipant) ValidateDar(_ context.Context, req *adminproto.ValidateDarRequest) (*adminproto.ValidateDarResponse, error) {
	return &adminproto.ValidateDarResponse{MainPackageId: packageID}, p.answer("validate", req.GetSynchronizerId())
}

func (p *connectedParticipant) VetDar(_ context.Context, req *adminproto.VetDarRequest) (*adminproto.VetDarResponse, error) {
	return &adminproto.VetDarResponse{}, p.answer("vet", req.GetSynchronizerId())
}

func (p *connectedParticipant) UnvetDar(_ context.Context, req *adminproto.UnvetDarRequest) (*adminproto.UnvetDarResponse, error) {
	return &adminproto.UnvetDarResponse{}, p.answer("unvet", req.GetSynchronizerId())
}

func startConnectedParticipant(t *testing.T, instance string, synchronizers ...string) *connectedParticipant {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &connectedParticipant{synchronizers: synchronizers, port: lis.Addr().(*net.TCPAddr).Port}
	srv := grpc.NewServer()
	adminproto.RegisterPackageServiceServer(srv, p)
	lapiv2.RegisterStateServiceServer(srv, p)
	adminv2.RegisterPartyManagementServiceServer(srv, p)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	s := registry.NewState(instance, "0.10.4")
	s.Status = registry.StatusRunning
	s.Topology = &registry.Topology{
		DefaultParticipant: "bank",
		Participants: []registry.Participant{{
			Name:          "bank",
			Synchronizers: synchronizers,
			Ports:         map[string]int{registry.PortAdmin: p.port, registry.PortLedger: p.port},
			Auth:          registry.ParticipantAuth{JWT: "jwt-bank"},
		}},
	}
	if err := registry.Write(s); err != nil {
		t.Fatal(err)
	}
	return p
}

func post(t *testing.T, url, contentType string, body io.Reader) string {
	t.Helper()
	resp, err := http.Post(url, contentType, body)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s %v", resp.StatusCode, raw, err)
	}
	return string(raw)
}

func TestDARsReachEverySynchronizerOfTheParticipant(t *testing.T) {
	command := func(args ...string) func(*testing.T, string) {
		return func(t *testing.T, project string) {
			t.Helper()
			args := slices.Clone(args)
			for i, a := range args {
				args[i] = strings.ReplaceAll(a, "PROJECT", project)
			}
			if stdout, stderr, err := runDAR(Command(false), append(args, "--instance", "lab")...); err != nil || stderr != "" {
				t.Fatalf("%v: %q %q", err, stdout, stderr)
			}
		}
	}
	upload := []string{"upload@global::1", "vet@settlement::1"}
	cases := map[string]struct {
		run      func(*testing.T, string)
		single   string
		multiple []string
	}{
		"dar upload":                 {command("upload", "PROJECT/daml.yaml"), "upload@", upload},
		"dar upload --dry-run":       {command("upload", "PROJECT/daml.yaml", "--dry-run"), "validate@", []string{"validate@global::1", "validate@settlement::1"}},
		"dar build-upload":           {command("build-upload", "--project", "PROJECT"), "upload@", upload},
		"dar build-upload --dry-run": {command("build-upload", "--project", "PROJECT", "--dry-run"), "validate@", []string{"validate@global::1", "validate@settlement::1"}},
		"dar remove":                 {command("remove", packageID), "unvet@", []string{"unvet@global::1", "unvet@settlement::1"}},
		"dar watch": {func(t *testing.T, project string) {
			conn := &connectFlags{Instance: "lab", Insecure: true}
			client, err := conn.connect(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = client.Close() }()
			var stdout, stderr bytes.Buffer
			if _, err := buildAndUploadWithPublish(t.Context(), "daml", project, client, conn.synchronizers, true, nil, &stdout, &stderr); err != nil {
				t.Fatalf("%v: %q %q", err, stdout.String(), stderr.String())
			}
		}, "upload@", upload},
		"upload in the Web UI": {func(t *testing.T, _ string) {
			srv, _ := darMux(t)
			body, contentType := darUploadBody(t, []string{"bank"}, "app.dar", []byte("dar-bytes"))
			if got := post(t, srv.URL+"/api/instances/lab/dar", contentType, body); !strings.Contains(got, `"ok": true`) {
				t.Errorf("response %s", got)
			}
		}, "upload@", upload},
		"vet in the Web UI": {func(t *testing.T, _ string) {
			srv, _ := darMux(t)
			post(t, srv.URL+"/api/instances/lab/dar/"+packageID+"/vetting/bank", "application/json", strings.NewReader(`{"vetted":true}`))
		}, "vet@", []string{"vet@global::1", "vet@settlement::1"}},
		"unvet in the Web UI": {func(t *testing.T, _ string) {
			srv, _ := darMux(t)
			post(t, srv.URL+"/api/instances/lab/dar/"+packageID+"/vetting/bank", "application/json", strings.NewReader(`{"vetted":false}`))
		}, "unvet@", []string{"unvet@global::1", "unvet@settlement::1"}},
	}
	for name, tc := range cases {
		for synchronizers, want := range map[string][]string{"global": {tc.single}, "global settlement": tc.multiple} {
			t.Run(name+"/"+synchronizers, func(t *testing.T) {
				project := damlProjectWithTool(t, "daml", `/bin/mkdir -p .daml/dist && echo dar > .daml/dist/app.dar`)
				p := startConnectedParticipant(t, "lab", strings.Fields(synchronizers)...)
				tc.run(t, project)
				if !slices.Equal(p.calls, want) {
					t.Errorf("calls %v, want %v", p.calls, want)
				}
			})
		}
	}
}

func TestUploadByAdminHostNamesTheInstanceFlag(t *testing.T) {
	t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
	p := startConnectedParticipant(t, "lab", "global", "settlement")
	dar := filepath.Join(t.TempDir(), "app.dar")
	if err := os.WriteFile(dar, []byte("dar"), 0o600); err != nil {
		t.Fatal(err)
	}
	host := "127.0.0.1:" + strconv.Itoa(p.port)
	_, stderr, err := runDAR(Command(false), "upload", dar, "--admin-host", host, "--token", "x")
	if exitCode(err) != 4 || !strings.Contains(stderr, "CANNOT_AUTODETECT_SYNCHRONIZER") || !strings.Contains(stderr, "only with --instance") {
		t.Errorf("exit %d: %q", exitCode(err), stderr)
	}
}
