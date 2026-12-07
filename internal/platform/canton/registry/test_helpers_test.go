package registry

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func dialAgainst(t *testing.T, h http.Handler) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := Dial(DialOptions{BaseURL: srv.URL, Token: StaticToken("unsafe-test-token")})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	return c
}
