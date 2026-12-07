package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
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
	BaseURL string

	Token TokenSource

	HTTPClient *http.Client

	UserAgent string

	HostHeader string

	Version string
}

type Client struct {
	baseURL    string
	token      TokenSource
	http       *http.Client
	userAgent  string
	hostHeader string
	version    string
}

func Dial(opts DialOptions) (*Client, error) {
	if opts.BaseURL == "" {
		return nil, errors.New("registry.Dial: BaseURL is required")
	}

	u, err := url.Parse(opts.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("registry.Dial: parse BaseURL %q: %w", opts.BaseURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("registry.Dial: BaseURL scheme must be http or https, got %q", u.Scheme)
	}

	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	ua := opts.UserAgent
	if ua == "" {
		ua = "canton-devkit/registry"
	}

	version := opts.Version
	if version == "" {
		version = "v2"
	}
	return &Client{
		baseURL:    strings.TrimRight(opts.BaseURL, "/"),
		token:      opts.Token,
		http:       httpClient,
		userAgent:  ua,
		hostHeader: opts.HostHeader,
		version:    version,
	}, nil
}

const maxResponseBytes = 4 << 20

func (c *Client) doJSON(ctx context.Context, method, path string, body, into any) error {
	var reqBody io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("registry.doJSON: marshal body: %w", err)
		}
		reqBody = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reqBody)
	if err != nil {
		return fmt.Errorf("registry.doJSON: build request %s %s: %w", method, path, err)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// Host-header override for nginx virtual-host routing (LocalNet
	// scan registry sits behind `server_name scan.<instance>.localhost`).
	// Setting req.Host — not req.Header.Set("Host", …) — is the correct knob;
	// net/http reads the Host field, not the header map, for the
	// request line's authority.
	if c.hostHeader != "" {
		req.Host = c.hostHeader
	}
	if c.token != nil {
		tok, err := c.token.Token(ctx)
		if err != nil {
			return fmt.Errorf("registry.doJSON: token source: %w", err)
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("registry.doJSON: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return &APIError{
			Method:     method,
			Path:       path,
			StatusCode: resp.StatusCode,
			Body:       string(body),
		}
	}

	if into == nil {
		return nil
	}

	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(into); err != nil {
		return fmt.Errorf("registry.doJSON: decode %s %s response: %w", method, path, err)
	}
	return nil
}

type APIError struct {
	Method     string
	Path       string
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("splice %s %s: HTTP %d: %s",
		e.Method, e.Path, e.StatusCode, e.Body)
}
