package widget

import (
	"testing"

	"example.com/fixture/internal/engine"
)

func TestNewWidget(t *testing.T) {
	if got := NewWidget("a").Count; got != engine.Limit {
		t.Fatalf("Count = %d, want %d", got, engine.Limit)
	}
}
