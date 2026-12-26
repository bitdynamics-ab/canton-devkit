package harness

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"
)

const probeTimeout = 15 * time.Second

func dialLocalhost(ctx context.Context, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		addr = net.JoinHostPort("127.0.0.1", port)
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
}

var localClient = &http.Client{
	Timeout: probeTimeout,
	Transport: &http.Transport{DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		return dialLocalhost(ctx, addr)
	}},
}

func GetHTTP(target string) ([]byte, error) {
	resp, err := localClient.Get(target)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK || len(body) == 0 {
		return nil, fmt.Errorf("GET %s: HTTP %d, %d bytes", target, resp.StatusCode, len(body))
	}
	return body, nil
}

func ProbeHTTP(target string) error {
	_, err := GetHTTP(target)
	return err
}

func ProbeJSONLedger(base string) error {
	return ProbeHTTP(strings.TrimRight(base, "/") + "/v2/version")
}

func ProbeBrowserAccess(base string) error {
	target := strings.TrimRight(base, "/") + "/v2/state/ledger-end"
	for method, want := range map[string]int{
		http.MethodOptions: http.StatusNoContent,
		http.MethodGet:     http.StatusUnauthorized,
	} {
		req, err := http.NewRequest(method, target, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Origin", "http://localhost:3000")
		if method == http.MethodOptions {
			req.Header.Set("Access-Control-Request-Method", http.MethodGet)
			req.Header.Set("Access-Control-Request-Headers", "authorization")
		}
		resp, err := localClient.Do(req)
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			return fmt.Errorf("%s %s from a browser: HTTP %d, want %d", method, target, resp.StatusCode, want)
		}
		if got := resp.Header.Values("Access-Control-Allow-Origin"); len(got) != 1 || got[0] != "*" {
			return fmt.Errorf("%s %s: Access-Control-Allow-Origin = %q, want one *", method, target, got)
		}
		if got := resp.Header.Get("Access-Control-Allow-Headers"); !strings.Contains(strings.ToLower(got), "authorization") {
			return fmt.Errorf("%s %s: Access-Control-Allow-Headers = %q, want Authorization", method, target, got)
		}
	}
	return nil
}

func ProbeGRPCLedger(target string) error {
	conn, err := grpc.NewClient("passthrough:///"+target,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(dialLocalhost))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	err = conn.Invoke(ctx, "/com.daml.ledger.api.v2.VersionService/GetLedgerApiVersion",
		&emptypb.Empty{}, &emptypb.Empty{})
	if err != nil {
		return fmt.Errorf("ledger version over gRPC at %s: %w", target, err)
	}
	return nil
}

func ProbeEndpoint(key, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	switch {
	case u.Scheme == "http" && strings.HasPrefix(key, "participant_json_"):
		if err := ProbeJSONLedger(raw); err != nil {
			return err
		}
		return ProbeBrowserAccess(raw)
	case u.Scheme == "http":
		return ProbeHTTP(raw)
	case u.Scheme == "grpc":
		return ProbeGRPCLedger(u.Host)
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	conn, err := dialLocalhost(ctx, u.Host)
	if err != nil {
		return err
	}
	return conn.Close()
}
