package stream

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestHub_SubscribeWithReplay_DrainsBufferedEvents(t *testing.T) {
	h := New()
	defer h.Close()

	const topic = "instance:demo"
	h.EnableBuffering(topic, 16)

	for _, id := range []string{"a", "b", "c"} {
		h.Publish(Event{SchemaVersion: 1, Topic: topic, ID: id})
	}

	ch, cancel := h.SubscribeWithReplay(topic)
	defer cancel()

	got := drainN(t, ch, 3, time.Second)
	want := []string{"a", "b", "c"}
	for i, ev := range got {
		if ev.ID != want[i] {
			t.Errorf("event %d: ID=%q, want %q", i, ev.ID, want[i])
		}
	}
}

func TestHub_SubscribeWithReplay_LiveEventsFollowReplay(t *testing.T) {
	h := New()
	defer h.Close()

	const topic = "instance:demo"
	h.EnableBuffering(topic, 16)
	h.Publish(Event{SchemaVersion: 1, Topic: topic, ID: "before-1"})
	h.Publish(Event{SchemaVersion: 1, Topic: topic, ID: "before-2"})

	ch, cancel := h.SubscribeWithReplay(topic)
	defer cancel()

	h.Publish(Event{SchemaVersion: 1, Topic: topic, ID: "after-1"})
	h.Publish(Event{SchemaVersion: 1, Topic: topic, ID: "after-2"})

	got := drainN(t, ch, 4, time.Second)
	want := []string{"before-1", "before-2", "after-1", "after-2"}
	for i, ev := range got {
		if ev.ID != want[i] {
			t.Errorf("event %d: ID=%q, want %q (full order: %v)",
				i, ev.ID, want[i], idsOf(got))
		}
	}
}

func TestHub_SubscribeWithReplay_NoBufferYieldsLiveOnly(t *testing.T) {
	h := New()
	defer h.Close()

	const topic = "instance:unknown"
	h.Publish(Event{SchemaVersion: 1, Topic: topic, ID: "pre"})

	ch, cancel := h.SubscribeWithReplay(topic)
	defer cancel()

	h.Publish(Event{SchemaVersion: 1, Topic: topic, ID: "post"})

	got := drainN(t, ch, 1, time.Second)
	if len(got) != 1 || got[0].ID != "post" {
		t.Errorf("got %v, want [post]", idsOf(got))
	}
}

func TestHub_EnableBuffering_RingEvictsOldest(t *testing.T) {
	h := New()
	defer h.Close()

	const topic = "instance:long"
	h.EnableBuffering(topic, 4)
	for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
		h.Publish(Event{SchemaVersion: 1, Topic: topic, ID: id})
	}

	ch, cancel := h.SubscribeWithReplay(topic)
	defer cancel()

	got := drainN(t, ch, 4, time.Second)
	want := []string{"c", "d", "e", "f"}
	for i, ev := range got {
		if ev.ID != want[i] {
			t.Errorf("event %d: ID=%q, want %q", i, ev.ID, want[i])
		}
	}
}

func TestHub_ClearBuffer_DropsReplayEvents(t *testing.T) {
	h := New()
	defer h.Close()

	const topic = "instance:cleared"
	h.EnableBuffering(topic, 8)
	h.Publish(Event{SchemaVersion: 1, Topic: topic, ID: "during"})
	h.ClearBuffer(topic)

	ch, cancel := h.SubscribeWithReplay(topic)
	defer cancel()

	select {
	case ev := <-ch:
		t.Errorf("unexpected event after ClearBuffer: %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}
}

func replayed(h *Hub, topic string) []string {
	ch, cancel := h.SubscribeWithReplay(topic)
	defer cancel()
	ids := []string{}
	for len(ch) > 0 {
		ids = append(ids, (<-ch).ID)
	}
	return ids
}

func TestHub_EndBuffer(t *testing.T) {
	const topic = "instance:ended"
	publish := func(h *Hub, id string) { h.Publish(Event{SchemaVersion: 1, Topic: topic, ID: id}) }

	t.Run("replays the ended run until it expires", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := New()
			defer h.Close()
			h.EnableBuffering(topic, 8)
			publish(h, "failed")
			h.EndBuffer(topic, time.Minute)
			time.Sleep(59 * time.Second)
			if got := replayed(h, topic); !slices.Equal(got, []string{"failed"}) {
				t.Fatalf("replayed %q before the buffer expired", got)
			}
			time.Sleep(2 * time.Second)
			if got := replayed(h, topic); len(got) != 0 {
				t.Fatalf("replayed %q after the buffer expired", got)
			}
		})
	})

	t.Run("a new run starts empty and outlives the old expiry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := New()
			defer h.Close()
			h.EnableBuffering(topic, 8)
			publish(h, "old")
			h.EndBuffer(topic, time.Minute)
			h.EnableBuffering(topic, 8)
			publish(h, "new")
			time.Sleep(2 * time.Minute)
			if got := replayed(h, topic); !slices.Equal(got, []string{"new"}) {
				t.Fatalf("replayed %q, want only the new run", got)
			}
		})
	})

	t.Run("without a buffer", func(t *testing.T) {
		h := New()
		defer h.Close()
		h.EndBuffer(topic, time.Minute)
	})
}

func TestHub_EnableBuffering_IsIdempotent(t *testing.T) {
	h := New()
	defer h.Close()

	const topic = "instance:idem"
	h.EnableBuffering(topic, 8)
	h.Publish(Event{SchemaVersion: 1, Topic: topic, ID: "first"})

	h.EnableBuffering(topic, 8)

	ch, cancel := h.SubscribeWithReplay(topic)
	defer cancel()

	got := drainN(t, ch, 1, time.Second)
	if len(got) != 1 || got[0].ID != "first" {
		t.Errorf("got %v, want [first] after idempotent EnableBuffering", idsOf(got))
	}
}

func TestHub_EnableBuffering_ResizeKeepsRecent(t *testing.T) {
	h := New()
	defer h.Close()

	const topic = "instance:resize"
	h.EnableBuffering(topic, 4)
	for _, id := range []string{"a", "b", "c", "d"} {
		h.Publish(Event{SchemaVersion: 1, Topic: topic, ID: id})
	}
	h.EnableBuffering(topic, 2)

	ch, cancel := h.SubscribeWithReplay(topic)
	defer cancel()
	got := drainN(t, ch, 2, time.Second)
	want := []string{"c", "d"}
	for i, ev := range got {
		if ev.ID != want[i] {
			t.Errorf("event %d: ID=%q, want %q", i, ev.ID, want[i])
		}
	}
}

func TestHub_TopicIsolation_ReplayDoesntCrossTopics(t *testing.T) {
	h := New()
	defer h.Close()

	h.EnableBuffering("instance:a", 8)
	h.EnableBuffering("instance:b", 8)

	h.Publish(Event{SchemaVersion: 1, Topic: "instance:a", ID: "a1"})
	h.Publish(Event{SchemaVersion: 1, Topic: "instance:b", ID: "b1"})
	h.Publish(Event{SchemaVersion: 1, Topic: "instance:a", ID: "a2"})

	chA, cancelA := h.SubscribeWithReplay("instance:a")
	defer cancelA()
	chB, cancelB := h.SubscribeWithReplay("instance:b")
	defer cancelB()

	gotA := drainN(t, chA, 2, time.Second)
	gotB := drainN(t, chB, 1, time.Second)

	if ids := idsOf(gotA); ids[0] != "a1" || ids[1] != "a2" {
		t.Errorf("topic A replay = %v, want [a1 a2]", ids)
	}
	if ids := idsOf(gotB); ids[0] != "b1" {
		t.Errorf("topic B replay = %v, want [b1]", ids)
	}
}

func TestHub_SubscribeWithReplay_RaceWithPublisher(t *testing.T) {
	h := New()
	defer h.Close()

	const topic = "instance:race"
	h.EnableBuffering(topic, 64)

	ctx, cancelPub := context.WithCancel(context.Background())
	defer cancelPub()
	var publishedIDs sync.Map
	go func() {
		i := uint64(0)
		for {
			select {
			case <-ctx.Done():
				return
			default:
				id := strconv.FormatUint(i, 10)
				publishedIDs.Store(id, i)
				h.Publish(Event{SchemaVersion: 1, Topic: topic, ID: id})
				i++
			}
		}
	}()

	time.Sleep(2 * time.Millisecond)

	ch, cancel := h.SubscribeWithReplay(topic)
	defer cancel()

	deadline := time.After(5 * time.Millisecond)
	got := []Event{}
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				goto done
			}
			got = append(got, ev)
		case <-deadline:
			goto done
		}
	}
done:
	cancelPub()

	seen := make(map[string]bool, len(got))
	for _, ev := range got {
		if ev.Topic == "dropped" {
			continue
		}
		if _, ok := publishedIDs.Load(ev.ID); !ok {
			t.Errorf("subscriber got unpublished event %q", ev.ID)
		}
		if seen[ev.ID] {
			t.Errorf("subscriber got duplicate event %q", ev.ID)
		}
		seen[ev.ID] = true
	}
	if len(got) == 0 {
		t.Error("expected at least some events, got none")
	}
}

func drainN(t *testing.T, ch <-chan Event, n int, timeout time.Duration) []Event {
	t.Helper()
	got := make([]Event, 0, n)
	deadline := time.After(timeout)
	for len(got) < n {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("channel closed early at %d/%d events", len(got), n)
			}
			got = append(got, ev)
		case <-deadline:
			t.Fatalf("timeout waiting for event %d/%d; got so far: %v",
				len(got)+1, n, idsOf(got))
		}
	}
	return got
}

func idsOf(events []Event) []string {
	out := make([]string, len(events))
	for i, ev := range events {
		out[i] = ev.ID
	}
	return out
}
