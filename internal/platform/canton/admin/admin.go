package admin

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"

	adminproto "github.com/digital-asset/dazl-client/v8/go/api/com/digitalasset/canton/admin/participant/v30"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

type Config struct {
	Host string

	Token string

	Insecure bool

	CACertFile string

	ServerName string
}

type Client struct {
	cc            *grpc.ClientConn
	Package       adminproto.PackageServiceClient
	Synchronizers adminproto.SynchronizerConnectivityServiceClient
}

func Connect(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.Host == "" {
		return nil, fmt.Errorf("canton admin: --admin-host is required")
	}

	creds, err := transportCreds(cfg)
	if err != nil {
		return nil, err
	}

	opts := []grpc.DialOption{
		grpc.WithTransportCredentials(creds),
		// Canton DARs can be 10s of MB; bump the default 4MiB receive
		// limit to 100MiB which covers everything we've seen in
		// Splice.
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(100 * 1024 * 1024)),
	}
	if cfg.Token != "" {
		opts = append(opts, grpc.WithPerRPCCredentials(bearerToken(cfg.Token, cfg.Insecure)))
	}

	cc, err := grpc.NewClient(cfg.Host, opts...)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", cfg.Host, err)
	}
	_ = ctx
	return NewWithConn(cc), nil
}

func (c *Client) Close() error {
	if c == nil || c.cc == nil {
		return nil
	}
	return c.cc.Close()
}

func NewWithConn(cc *grpc.ClientConn) *Client {
	return &Client{
		cc:            cc,
		Package:       adminproto.NewPackageServiceClient(cc),
		Synchronizers: adminproto.NewSynchronizerConnectivityServiceClient(cc),
	}
}

func transportCreds(cfg Config) (credentials.TransportCredentials, error) {
	if cfg.Insecure {
		return insecure.NewCredentials(), nil
	}
	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: cfg.ServerName,
	}
	if cfg.CACertFile != "" {
		pem, err := os.ReadFile(cfg.CACertFile)
		if err != nil {
			return nil, fmt.Errorf("read CA cert %s: %w", cfg.CACertFile, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("no PEM certs found in %s", cfg.CACertFile)
		}
		tlsCfg.RootCAs = pool
	}
	return credentials.NewTLS(tlsCfg), nil
}

type bearerCreds struct {
	token            string
	allowInsecureTLS bool
}

func bearerToken(token string, allowInsecure bool) credentials.PerRPCCredentials {
	return &bearerCreds{token: token, allowInsecureTLS: allowInsecure}
}

func (b *bearerCreds) GetRequestMetadata(_ context.Context, _ ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + b.token}, nil
}

func (b *bearerCreds) RequireTransportSecurity() bool {
	return !b.allowInsecureTLS
}

func WithAuthMetadata(ctx context.Context, token string) context.Context {
	if token == "" {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
}
