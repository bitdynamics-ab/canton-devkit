package engine_test

import (
	"testing"

	"example.com/fixture/internal/engine"
	"example.com/fixture/internal/features/widget"
)

func TestRun(t *testing.T) {
	if engine.Run("x") == "" {
		t.Fatal("empty run")
	}
	if widget.NewWidget("x").Label() == "" {
		t.Fatal("empty label")
	}
}
