package telemetry

import "sync"

type Sink interface {
	Inc(chart, bucket string)
	Persist()
}

type noopSink struct{}

func (noopSink) Inc(string, string) {}
func (noopSink) Persist()           {}

var (
	mu      sync.Mutex
	current Sink = noopSink{}
)

func Install(s Sink) {
	mu.Lock()
	defer mu.Unlock()
	if s == nil {
		s = noopSink{}
	}
	current = s
	onceMu.Lock()
	defer onceMu.Unlock()
	clear(onceSet)
}

func Inc(chart, bucket string) {
	if !allowed(chart, bucket) {
		return
	}
	mu.Lock()
	s := current
	mu.Unlock()
	s.Inc(chart, bucket)
}

var (
	onceMu  sync.Mutex
	onceSet = map[string]struct{}{}
)

func IncOnce(chart, bucket string) {
	key := chart + "\x00" + bucket
	onceMu.Lock()
	if _, seen := onceSet[key]; seen {
		onceMu.Unlock()
		return
	}
	onceSet[key] = struct{}{}
	onceMu.Unlock()
	Inc(chart, bucket)
}

func Persist() {
	mu.Lock()
	s := current
	mu.Unlock()
	s.Persist()
}

type counterSink struct {
	mu       sync.Mutex
	channel  string
	counters map[string]map[string]int
}

func NewSink(channel string) Sink {
	return &counterSink{channel: channel, counters: map[string]map[string]int{}}
}

func (c *counterSink) Inc(chart, bucket string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.counters[chart]
	if m == nil {
		m = map[string]int{}
		c.counters[chart] = m
	}
	m[bucket]++
}

func (c *counterSink) Persist() {
	c.mu.Lock()
	snapshot := c.counters
	c.counters = map[string]map[string]int{}
	c.mu.Unlock()
	if len(snapshot) == 0 {
		return
	}
	if debugEnabled() {
		debugDump(currentPeriod(), snapshot)
		return
	}
	_ = mergePeriod(snapshot)
	tryUpload()
}
