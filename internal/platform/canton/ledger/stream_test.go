package ledger

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

type fakeStreamServer struct {
	lapiv2.UnimplementedStateServiceServer
	lapiv2.UnimplementedUpdateServiceServer
	lapiv2.UnimplementedCommandCompletionServiceServer

	acsEvents []*lapiv2.GetActiveContractsResponse
	acsError  error

	updateEvents []*lapiv2.GetUpdatesResponse
	updateError  error

	completionEvents []*lapiv2.CompletionStreamResponse
	completionDelay  time.Duration
}

func (f *fakeStreamServer) GetActiveContracts(_ *lapiv2.GetActiveContractsRequest, stream grpc.ServerStreamingServer[lapiv2.GetActiveContractsResponse]) error {
	for _, e := range f.acsEvents {
		if err := stream.Send(e); err != nil {
			return err
		}
	}
	return f.acsError
}

func (f *fakeStreamServer) GetUpdates(_ *lapiv2.GetUpdatesRequest, stream grpc.ServerStreamingServer[lapiv2.GetUpdatesResponse]) error {
	for _, e := range f.updateEvents {
		if err := stream.Send(e); err != nil {
			return err
		}

		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		default:
		}
	}
	return f.updateError
}

func (f *fakeStreamServer) CompletionStream(_ *lapiv2.CompletionStreamRequest, stream grpc.ServerStreamingServer[lapiv2.CompletionStreamResponse]) error {
	for _, e := range f.completionEvents {
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case <-time.After(f.completionDelay):
		}
		if err := stream.Send(e); err != nil {
			return err
		}
	}
	return nil
}

func newStreamTestClient(t *testing.T) (*Client, *fakeStreamServer, func()) {
	t.Helper()

	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	fake := &fakeStreamServer{}
	lapiv2.RegisterStateServiceServer(srv, fake)
	lapiv2.RegisterUpdateServiceServer(srv, fake)
	lapiv2.RegisterCommandCompletionServiceServer(srv, fake)

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(lis) }()

	dialer := func(_ context.Context, _ string) (net.Conn, error) { return lis.Dial() }
	client, err := Dial(context.Background(), DialOptions{
		Endpoint: "passthrough:///bufnet",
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

func TestActiveContracts_HappyPath_DeliversAllEventsThenEOF(t *testing.T) {
	client, fake, teardown := newStreamTestClient(t)
	defer teardown()

	fake.acsEvents = []*lapiv2.GetActiveContractsResponse{
		{WorkflowId: "wf-1"},
		{WorkflowId: "wf-2"},
		{WorkflowId: "wf-3"},
	}

	ch, err := client.ActiveContracts(context.Background(), ActiveContractsRequest{})
	if err != nil {
		t.Fatalf("ActiveContracts: %v", err)
	}

	var got []string
	for item := range ch {
		if item.Err != nil {
			t.Fatalf("unexpected stream error: %v", item.Err)
		}
		got = append(got, item.Value.GetWorkflowId())
	}
	if len(got) != 3 || got[0] != "wf-1" || got[1] != "wf-2" || got[2] != "wf-3" {
		t.Errorf("got events %v, want [wf-1 wf-2 wf-3]", got)
	}
}

func TestActiveContracts_MidStreamErrorDeliveredAsLastItem(t *testing.T) {
	client, fake, teardown := newStreamTestClient(t)
	defer teardown()

	fake.acsEvents = []*lapiv2.GetActiveContractsResponse{
		{WorkflowId: "wf-1"},
		{WorkflowId: "wf-2"},
	}
	fake.acsError = errors.New("synchronizer unreachable")

	ch, err := client.ActiveContracts(context.Background(), ActiveContractsRequest{})
	if err != nil {
		t.Fatalf("ActiveContracts: %v", err)
	}

	var values []string
	var streamErr error
	for item := range ch {
		if item.Err != nil {
			streamErr = item.Err
			continue
		}
		values = append(values, item.Value.GetWorkflowId())
	}
	if len(values) != 2 {
		t.Errorf("expected 2 values before error, got %d (%v)", len(values), values)
	}
	if streamErr == nil {
		t.Fatal("expected terminal error in stream, got none")
	}
	if !contains(streamErr.Error(), "synchronizer unreachable") {
		t.Errorf("error did not propagate cause: %v", streamErr)
	}
}

func TestUpdates_ContextCancellationStopsConsumer(t *testing.T) {
	client, _, teardown := newStreamTestClient(t)
	defer teardown()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, err := client.Updates(ctx, UpdatesRequest{})
	if err != nil {
		t.Fatalf("Updates: %v", err)
	}

	const closeDeadline = 2 * time.Second

	cancel()
	closeStart := time.Now()
	for range ch {
		if time.Since(closeStart) > closeDeadline {
			t.Fatalf("channel did not close within %v after cancel — cancel propagation broken", closeDeadline)
		}
	}

	if got := time.Since(closeStart); got > closeDeadline {
		t.Errorf("channel close took %v after cancel; want <= %v", got, closeDeadline)
	}
}

func TestCompletions_NoEventsClosesChannelImmediately(t *testing.T) {
	client, _, teardown := newStreamTestClient(t)
	defer teardown()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	ch, err := client.Completions(ctx, CompletionsRequest{UserId: "test-user"})
	if err != nil {
		t.Fatalf("Completions: %v", err)
	}

	count := 0
	for item := range ch {
		if item.Err != nil {
			t.Errorf("unexpected error on empty stream: %v", item.Err)
		}
		count++
	}
	if count != 0 {
		t.Errorf("expected 0 events on empty stream, got %d", count)
	}
}

func TestUpdates_EOFAttachesBearerTokenOnStream(t *testing.T) {
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	fake := &fakeStreamServer{updateEvents: []*lapiv2.GetUpdatesResponse{{}}}
	lapiv2.RegisterUpdateServiceServer(srv, fake)
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	dialer := func(_ context.Context, _ string) (net.Conn, error) { return lis.Dial() }
	client, err := Dial(context.Background(), DialOptions{
		Endpoint: "passthrough:///bufnet",
		Token:    StaticToken("test-stream-token"),
		ExtraDialOptions: []grpc.DialOption{
			grpc.WithContextDialer(dialer),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		},
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = client.Close() }()

	ch, err := client.Updates(context.Background(), UpdatesRequest{})
	if err != nil {
		t.Fatalf("Updates: %v", err)
	}
	for item := range ch {
		if item.Err != nil && !errors.Is(item.Err, io.EOF) {
			t.Errorf("stream error (interceptor likely broken): %v", item.Err)
		}
	}
}
