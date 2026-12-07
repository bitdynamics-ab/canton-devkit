package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	lapiv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2"
	adminv2 "github.com/digital-asset/dazl-client/v8/go/api/com/daml/ledger/api/v2/admin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

type TokenSourceFunc func(ctx context.Context) (string, error)

func (f TokenSourceFunc) Token(ctx context.Context) (string, error) { return f(ctx) }

func StaticToken(t string) TokenSource {
	return TokenSourceFunc(func(context.Context) (string, error) { return t, nil })
}

type DialOptions struct {
	Endpoint string

	Token TokenSource

	DialTimeout time.Duration

	ExtraDialOptions []grpc.DialOption

	PlainText bool
}

type Client struct {
	conn  *grpc.ClientConn
	token TokenSource

	state       lapiv2.StateServiceClient
	update      lapiv2.UpdateServiceClient
	eventQuery  lapiv2.EventQueryServiceClient
	pkg         lapiv2.PackageServiceClient
	cmdSubmit   lapiv2.CommandSubmissionServiceClient
	cmdComplete lapiv2.CommandCompletionServiceClient
	cmd         lapiv2.CommandServiceClient
	version     lapiv2.VersionServiceClient

	partyMgmt   adminv2.PartyManagementServiceClient
	packageMgmt adminv2.PackageManagementServiceClient

	userMgmt adminv2.UserManagementServiceClient
}

func Dial(ctx context.Context, opts DialOptions) (*Client, error) {
	if opts.Endpoint == "" {
		return nil, errors.New("ledger.Dial: Endpoint is required")
	}

	dialOpts := []grpc.DialOption{}

	// Transport credentials contract:
	//   - PlainText=true  → we inject WithTransportCredentials(insecure).
	//   - PlainText=false → we add NOTHING here; the caller MUST supply a
	//     real credentials.NewTLS(...) via ExtraDialOptions. If they
	//     forget, grpc.NewClient fails at Dial time with "no transport
	//     security set" — the fail-closed behaviour we want.
	//
	// The grpc rule that "last creds option wins" still applies if the
	// caller wants to override our insecure default (rare; mostly tests).
	if opts.PlainText {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	}

	if opts.Token != nil {
		dialOpts = append(dialOpts,
			grpc.WithUnaryInterceptor(unaryAuthInterceptor(opts.Token)),
			grpc.WithStreamInterceptor(streamAuthInterceptor(opts.Token)),
		)
	}

	dialOpts = append(dialOpts, opts.ExtraDialOptions...)

	conn, err := grpc.NewClient(opts.Endpoint, dialOpts...)
	if err != nil {
		return nil, fmt.Errorf("ledger.Dial: grpc.NewClient(%q): %w", opts.Endpoint, err)
	}

	return &Client{
		conn:        conn,
		token:       opts.Token,
		state:       lapiv2.NewStateServiceClient(conn),
		update:      lapiv2.NewUpdateServiceClient(conn),
		eventQuery:  lapiv2.NewEventQueryServiceClient(conn),
		pkg:         lapiv2.NewPackageServiceClient(conn),
		cmdSubmit:   lapiv2.NewCommandSubmissionServiceClient(conn),
		cmdComplete: lapiv2.NewCommandCompletionServiceClient(conn),
		cmd:         lapiv2.NewCommandServiceClient(conn),
		version:     lapiv2.NewVersionServiceClient(conn),
		partyMgmt:   adminv2.NewPartyManagementServiceClient(conn),
		packageMgmt: adminv2.NewPackageManagementServiceClient(conn),
		userMgmt:    adminv2.NewUserManagementServiceClient(conn),
	}, nil
}

func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func unaryAuthInterceptor(src TokenSource) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any,
		cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		ctx, err := withBearerToken(ctx, src)
		if err != nil {
			return fmt.Errorf("ledger auth: %w", err)
		}
		return invoker(ctx, method, req, reply, cc, opts...)
	}
}

func streamAuthInterceptor(src TokenSource) grpc.StreamClientInterceptor {
	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn,
		method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		ctx, err := withBearerToken(ctx, src)
		if err != nil {
			return nil, fmt.Errorf("ledger auth: %w", err)
		}
		return streamer(ctx, desc, cc, method, opts...)
	}
}

func withBearerToken(ctx context.Context, src TokenSource) (context.Context, error) {
	tok, err := src.Token(ctx)
	if err != nil {
		return ctx, err
	}
	if tok == "" {
		return ctx, nil
	}

	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+tok), nil
}
