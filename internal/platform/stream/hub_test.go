package stream

import (
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHub_PublishReachesAllSubscribers(t *testing.T) {
	h := New()
	a, cancelA := h.Subscribe("services")
	defer cancelA()
	b, cancelB := h.Subscribe("services", "metrics")
	defer cancelB()
	c, cancelC := h.Subscribe()
	defer cancelC()

	got := h.Publish(Event{Topic: "services", Data: []byte("x")})
	if got != 3 {
		t.Errorf("delivered to %d, want 3", got)
	}
	for _, ch := range []<-chan Event{a, b, c} {
		select {
		case e := <-ch:
			if e.Topic != "services" || string(e.Data) != "x" {
				t.Errorf("unexpected event: %+v", e)
			}
		case <-time.After(200 * time.Millisecond):
			t.Error("subscriber didn't receive event")
		}
	}
}

func TestHub_TopicFilterExcludesUninterested(t *testing.T) {
	h := New()
	metricsOnly, cancel := h.Subscribe("metrics")
	defer cancel()

	h.Publish(Event{Topic: "services", Data: []byte("nope")})
	select {
	case e := <-metricsOnly:
		t.Errorf("metrics-only subscriber got services event: %+v", e)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestHub_DropOldestUnderBackpressure(t *testing.T) {
	h := NewWithBuffer(2)
	_, cancel := h.Subscribe()
	defer cancel()

	deadline := make(chan struct{})
	go func() {
		for i := 0; i < 5; i++ {
			h.Publish(Event{Topic: "x", Data: []byte{byte('0' + i)}})
		}
		close(deadline)
	}()

	select {
	case <-deadline:
	case <-time.After(time.Second):
		t.Fatal("Publish blocked under backpressure — slow-client invariant violated")
	}

	stats := h.Stats()
	if stats.Dropped == 0 {
		t.Errorf("Stats.Dropped = 0, want >0 — drop-oldest didn't increment counter")
	}
	if stats.Published != 5 {
		t.Errorf("Stats.Published = %d, want 5", stats.Published)
	}
}

func TestHub_DroppedEventPrependedAfterBackpressure(t *testing.T) {
	h := NewWithBuffer(2)
	ch, cancel := h.Subscribe()
	defer cancel()

	h.Publish(Event{Topic: "x", Data: []byte("1")})
	h.Publish(Event{Topic: "x", Data: []byte("2")})
	h.Publish(Event{Topic: "x", Data: []byte("3")})
	<-ch
	h.Publish(Event{Topic: "x", Data: []byte("4")})

	sawDropped := false
	for i := 0; i < 4; i++ {
		select {
		case e := <-ch:
			if e.Topic == "dropped" {
				sawDropped = true
			}
		case <-time.After(200 * time.Millisecond):
			i = 4
		}
	}
	if !sawDropped {
		t.Error("no 'dropped' synthetic event observed after backpressure — client wouldn't know to refetch")
	}
}

func TestHub_CancelClosesChannelAndStops(t *testing.T) {
	h := New()
	ch, cancel := h.Subscribe()
	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Error("channel was not closed by cancel")
		}
	case <-time.After(100 * time.Millisecond):
		t.Error("recv from canceled channel blocked — channel wasn't closed")
	}
	if got := h.Publish(Event{Topic: "x"}); got != 0 {
		t.Errorf("published to %d after cancel, want 0", got)
	}
}

func TestHub_ConcurrentPublishersAndSubscribers(t *testing.T) {
	h := New()
	const n = 100

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		ch, cancel := h.Subscribe()
		go func() {
			defer wg.Done()
			defer cancel()
			received := 0
			for received < n*4 {
				select {
				case _, ok := <-ch:
					if !ok {
						return
					}
					received++
				case <-time.After(2 * time.Second):
					return
				}
			}
		}()
	}

	for i := 0; i < 4; i++ {
		go func() {
			for j := 0; j < n; j++ {
				h.Publish(Event{Topic: "x"})
			}
		}()
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("subscribers did not drain within timeout")
	}
}

func TestNewWithBuffer_MinimumOne(t *testing.T) {
	h := NewWithBuffer(0)
	if h.bufLen != 1 {
		t.Errorf("buf=0 produced bufLen=%d, want 1 (zero-cap channel would block all sends)", h.bufLen)
	}
	h = NewWithBuffer(-5)
	if h.bufLen != 1 {
		t.Errorf("buf=-5 produced bufLen=%d, want 1", h.bufLen)
	}
}

func TestEvent_CarriesSchemaVersion(t *testing.T) {
	rt := reflect.TypeOf(Event{})
	f, ok := rt.FieldByName("SchemaVersion")
	if !ok {
		t.Fatal("Event missing SchemaVersion field — wire-level handshake regressed")
	}
	if f.Type.Kind() != reflect.Int {
		t.Errorf("Event.SchemaVersion kind = %v, want int", f.Type.Kind())
	}
	if tag := f.Tag.Get("json"); tag != "schema_version" {
		t.Errorf(`Event.SchemaVersion json tag = %q, want "schema_version"`, tag)
	}
	if EventSchemaVersion < 1 {
		t.Errorf("EventSchemaVersion = %d; expected >= 1", EventSchemaVersion)
	}
}

func TestHub_NoSendOnClosedChannelAcrossCancelRace(t *testing.T) {
	h := New()
	const rounds = 500

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("panic during cancel/publish race: %v", r)
		}
	}()

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				h.Publish(Event{Topic: "x"})
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				_, cancel := h.Subscribe()
				cancel()
			}
		}()
	}
	wg.Wait()
}

func TestHub_DropAccountingUnderConcurrentLoad(t *testing.T) {
	h := NewWithBuffer(8)
	ch, cancel := h.Subscribe()
	defer cancel()

	const total = 2000
	var publishWG sync.WaitGroup
	for i := 0; i < 4; i++ {
		publishWG.Add(1)
		go func() {
			defer publishWG.Done()
			for j := 0; j < total/4; j++ {
				h.Publish(Event{Topic: "x"})
			}
		}()
	}

	var delivered atomic.Uint64
	go func() {
		for range ch {
			delivered.Add(1)
			time.Sleep(50 * time.Microsecond)
		}
	}()

	publishWG.Wait()
	time.Sleep(500 * time.Millisecond)

	stats := h.Stats()
	if stats.Published != total {
		t.Errorf("Published = %d, want %d", stats.Published, total)
	}
	if stats.Dropped == 0 {
		t.Errorf("Stats.Dropped = 0 under heavy backpressure — drop accounting regressed")
	}
	got := delivered.Load() + stats.Dropped
	if got+10 < uint64(total) {
		t.Errorf("delivered+dropped = %d, want >= %d (lost %d events to bad accounting)",
			got, total, uint64(total)-got)
	}
}

func TestHub_NoGoroutineLeakAfterDisconnects(t *testing.T) {
	h := New()
	const cycles = 200
	for i := 0; i < cycles; i++ {
		_, cancel := h.Subscribe()
		cancel()
	}
	if got := h.Stats().Subscribers; got != 0 {
		t.Errorf("Stats.Subscribers = %d after %d connect+cancel cycles, want 0 — cancel path leaks",
			got, cycles)
	}
}

func TestHub_SlowClientDoesNotBlockOthers(t *testing.T) {
	h := NewWithBuffer(2)
	_, stuckCancel := h.Subscribe()
	defer stuckCancel()

	fast, fastCancel := h.Subscribe()
	defer fastCancel()

	deadline := make(chan struct{})
	go func() {
		for i := 0; i < 50; i++ {
			h.Publish(Event{Topic: "x", Data: []byte{byte(i)}})
		}
		close(deadline)
	}()

	select {
	case <-deadline:
	case <-time.After(time.Second):
		t.Fatal("Publish loop blocked — slow stuck subscriber back-pressured the publisher")
	}

	fastCount := 0
	timeout := time.After(500 * time.Millisecond)
	for {
		select {
		case _, ok := <-fast:
			if !ok {
				return
			}
			fastCount++
			if fastCount >= 10 {
				return
			}
		case <-timeout:
			if fastCount == 0 {
				t.Error("fast subscriber received 0 events — slow client blocked others")
			}
			return
		}
	}
}

func TestHub_NoGoroutineLeakAfterChurn(t *testing.T) {
	for i := 0; i < 5; i++ {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	baseline := runtime.NumGoroutine()

	h := New()
	const cycles = 200
	for i := 0; i < cycles; i++ {
		_, cancel := h.Subscribe()
		cancel()
	}

	for i := 0; i < 10; i++ {
		runtime.GC()
		if runtime.NumGoroutine() <= baseline+2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	got := runtime.NumGoroutine()
	if got > baseline+2 {
		t.Errorf("goroutine count went %d → %d after %d subscribe+cancel cycles (delta %d) — leak",
			baseline, got, cycles, got-baseline)
	}
}

func TestHub_CloseDisconnectsActiveSubscribers(t *testing.T) {
	h := New()
	chA, cancelA := h.Subscribe()
	defer cancelA()
	chB, cancelB := h.Subscribe()
	defer cancelB()

	h.Close()

	for i, ch := range []<-chan Event{chA, chB} {
		select {
		case _, ok := <-ch:
			if ok {
				t.Errorf("channel %d: recv got non-zero value, want closed", i)
			}
		case <-time.After(time.Second):
			t.Errorf("channel %d: recv blocked, want closed", i)
		}
	}
	if got := h.Publish(Event{Topic: "x"}); got != 0 {
		t.Errorf("Publish after Close delivered to %d subs, want 0", got)
	}
}

func TestHub_CloseIsIdempotent(t *testing.T) {
	h := New()
	_, _ = h.Subscribe()

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Close panicked on second call: %v", r)
		}
	}()
	h.Close()
	h.Close()
}

func TestHub_MultiPublisherSerialisedDeliveryNoDoubleDrop(t *testing.T) {
	h := NewWithBuffer(4)
	ch, cancel := h.Subscribe()
	defer cancel()

	const perPub = 250
	const publishers = 4
	const total = perPub * publishers

	var delivered atomic.Uint64
	go func() {
		for ev := range ch {
			if ev.Topic == "dropped" {
				continue
			}
			delivered.Add(1)
		}
	}()

	var wg sync.WaitGroup
	for i := 0; i < publishers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perPub; j++ {
				h.Publish(Event{Topic: "x"})
			}
		}()
	}
	wg.Wait()
	time.Sleep(200 * time.Millisecond)

	stats := h.Stats()
	d := delivered.Load()
	if stats.Published != total {
		t.Errorf("Published = %d, want %d", stats.Published, total)
	}
	if stats.Dropped > uint64(total) {
		t.Errorf("Dropped = %d > Published = %d — double-drain regression",
			stats.Dropped, total)
	}
	if d > uint64(total) {
		t.Errorf("delivered (real) = %d > Published = %d — fabricated events",
			d, total)
	}
}
