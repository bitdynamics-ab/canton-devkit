package ledger

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"
)

type fakeStateServer struct {
	lapiv2.UnimplementedStateServiceServer

	offset int64
	err    error

	lastAuth string
}

func (f *fakeStateServer) GetLedgerEnd(ctx context.Context, _ *lapiv2.GetLedgerEndRequest) (*lapiv2.GetLedgerEndResponse, error) {
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get("authorization"); len(v) > 0 {
			f.lastAuth = v[0]
		}
	}
	if f.err != nil {
		return nil, f.err
	}
	return &lapiv2.GetLedgerEndResponse{Offset: f.offset}, nil
}

func newTestClient(t *testing.T, token TokenSource) (*Client, *fakeStateServer, func()) {
	t.Helper()

	const bufSize = 1 << 20
	lis := bufconn.Listen(bufSize)

	srv := grpc.NewServer()
	fake := &fakeStateServer{}
	lapiv2.RegisterStateServiceServer(srv, fake)

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(lis) }()

	dialer := func(_ context.Context, _ string) (net.Conn, error) { return lis.Dial() }

	client, err := Dial(context.Background(), DialOptions{
		// `passthrough://` scheme bypasses grpc.NewClient's default DNS
		// resolver (which would reject "bufnet" with "produced zero
		// addresses"). The bufconn dialer overrides the address anyway —
		// only the resolver indirection matters here.
		Endpoint: "passthrough:///bufnet",
		Token:    token,
		ExtraDialOptions: []grpc.DialOption{
			grpc.WithContextDialer(dialer),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		},
	})
	if err != nil {
		_ = lis.Close()
		srv.Stop()
		t.Fatalf("Dial: %v", err)
	}

	teardown := func() {
		_ = client.Close()
		srv.Stop()
		_ = lis.Close()

		select {
		case <-serveErr:
		case <-time.After(time.Second):
			t.Log("warning: serve goroutine did not exit within 1s")
		}
	}
	return client, fake, teardown
}

func TestDial_RejectsEmptyEndpoint(t *testing.T) {
	_, err := Dial(context.Background(), DialOptions{Endpoint: ""})
	if err == nil {
		t.Fatal("expected error for empty Endpoint, got nil")
	}
	const want = "Endpoint is required"
	if got := err.Error(); !contains(got, want) {
		t.Errorf("error = %q, want substring %q", got, want)
	}
}

func TestLedgerEnd_HappyPath(t *testing.T) {
	client, fake, teardown := newTestClient(t, StaticToken("test-token"))
	defer teardown()

	fake.offset = 42

	got, err := client.LedgerEnd(context.Background())
	if err != nil {
		t.Fatalf("LedgerEnd: %v", err)
	}
	if got.Offset != 42 {
		t.Errorf("Offset = %d, want 42", got.Offset)
	}
}

func TestLedgerEnd_AttachesBearerToken(t *testing.T) {
	client, fake, teardown := newTestClient(t, StaticToken("eyJfake.token.value"))
	defer teardown()

	if _, err := client.LedgerEnd(context.Background()); err != nil {
		t.Fatalf("LedgerEnd: %v", err)
	}

	const want = "Bearer eyJfake.token.value"
	if fake.lastAuth != want {
		t.Errorf("server saw authorization=%q, want %q", fake.lastAuth, want)
	}
}

func TestLedgerEnd_NoTokenSourceOmitsHeader(t *testing.T) {
	client, fake, teardown := newTestClient(t, nil)
	defer teardown()

	if _, err := client.LedgerEnd(context.Background()); err != nil {
		t.Fatalf("LedgerEnd: %v", err)
	}
	if fake.lastAuth != "" {
		t.Errorf("server saw authorization=%q, expected no header", fake.lastAuth)
	}
}

func TestLedgerEnd_TokenSourceErrorPropagates(t *testing.T) {
	failingToken := TokenSourceFunc(func(context.Context) (string, error) {
		return "", errors.New("sign failed: role unknown")
	})
	client, fake, teardown := newTestClient(t, failingToken)
	defer teardown()

	_, err := client.LedgerEnd(context.Background())
	if err == nil {
		t.Fatal("expected error from token source, got nil")
	}
	if !contains(err.Error(), "sign failed: role unknown") {
		t.Errorf("error chain missing cause: %v", err)
	}
	if fake.lastAuth != "" {
		t.Errorf("server should not have been called; saw auth=%q", fake.lastAuth)
	}
}

func TestLedgerEnd_ServerErrorWrapped(t *testing.T) {
	client, fake, teardown := newTestClient(t, nil)
	defer teardown()

	fake.err = errors.New("simulated participant outage")

	_, err := client.LedgerEnd(context.Background())
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !contains(err.Error(), "ledger.LedgerEnd:") {
		t.Errorf("error not wrapped with method prefix: %v", err)
	}
}

func TestClose_IsIdempotent(t *testing.T) {
	client, _, teardown := newTestClient(t, nil)
	defer teardown()

	if err := client.Close(); err != nil {
		t.Errorf("first Close: %v", err)
	}

	_ = client.Close()
}

func TestClose_OnNilClientIsSafe(t *testing.T) {
	var c *Client
	if err := c.Close(); err != nil {
		t.Errorf("Close(nil) returned %v, want nil", err)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
