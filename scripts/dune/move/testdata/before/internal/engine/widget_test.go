package engine

import "testing"

func TestNewWidget(t *testing.T) {
	if got := NewWidget("a").Count; got != Limit {
		t.Fatalf("Count = %d, want %d", got, Limit)
	}
}
