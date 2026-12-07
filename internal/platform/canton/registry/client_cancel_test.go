package registry

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDoJSON_ContextCanceledPropagates(t *testing.T) {
	c := dialAgainst(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := c.GetDsoInfo(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

func TestDoJSON_SuccessBodyCapped(t *testing.T) {
	c := dialAgainst(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		_, _ = io.WriteString(w, `{"x":"`)
		_, _ = io.WriteString(w, strings.Repeat("a", maxResponseBytes+1024))
		_, _ = io.WriteString(w, `"}`)
	}))

	if _, err := c.GetDsoInfo(context.Background()); err == nil {
		t.Fatal("expected a decode error: the over-cap body should be truncated")
	}
}
