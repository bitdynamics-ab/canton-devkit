package token

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestRedactJWTs(t *testing.T) {
	fakeJWT := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJhbGljZSJ9.c2lnbmF0dXJlLWJ5dGVz"

	t.Run("masks an embedded token", func(t *testing.T) {
		in := fmt.Errorf("dial failed with token %s: unauthorized", fakeJWT)
		got := redactJWTs(in)
		if strings.Contains(got.Error(), fakeJWT) {
			t.Fatalf("token leaked through redaction: %s", got.Error())
		}
		if !strings.Contains(got.Error(), "[redacted-jwt]") {
			t.Errorf("expected redaction marker, got: %s", got.Error())
		}
		if !strings.Contains(got.Error(), "unauthorized") {
			t.Errorf("dropped surrounding context: %s", got.Error())
		}
	})

	t.Run("nil passes through", func(t *testing.T) {
		if redactJWTs(nil) != nil {
			t.Error("redactJWTs(nil) should be nil")
		}
	})

	t.Run("clean error preserved verbatim (incl. wrapping)", func(t *testing.T) {
		sentinel := errors.New("read instance state: not found")
		got := redactJWTs(fmt.Errorf("wrap: %w", sentinel))
		if !errors.Is(got, sentinel) {
			t.Errorf("clean error lost its wrapping chain")
		}
	})
}
