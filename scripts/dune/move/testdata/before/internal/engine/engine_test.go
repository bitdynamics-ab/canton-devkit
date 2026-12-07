package engine_test

import (
	"testing"

	"example.com/fixture/internal/engine"
)

func TestRun(t *testing.T) {
	if engine.Run("x") == "" {
		t.Fatal("empty run")
	}
	if engine.NewWidget("x").Label() == "" {
		t.Fatal("empty label")
	}
}
