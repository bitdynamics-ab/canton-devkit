package observability

import (
	"strings"
	"testing"
)

func TestSummaryQueries_AllHeadlinesPresent(t *testing.T) {
	want := []headline{
		headlineLedgerTPS,
		headlineMediatorAvg,
		headlineMediatorP50,
		headlineMediatorP95,
		headlineMediatorP99,
		headlineHeapUsed,
		headlinePostgresConn,
	}
	for _, h := range want {
		if _, ok := summaryQueries[h]; !ok {
			t.Errorf("SummaryQueries missing headline %q", h)
		}
	}
	if len(summaryQueries) != len(want) {
		t.Errorf("SummaryQueries len = %d, want %d (unexpected addition?)",
			len(summaryQueries), len(want))
	}
}

func TestLatencyQuantiles_WellFormed(t *testing.T) {
	cases := []struct {
		h    headline
		want string
	}{
		{headlineMediatorP50, "histogram_quantile(0.50,"},
		{headlineMediatorP95, "histogram_quantile(0.95,"},
		{headlineMediatorP99, "histogram_quantile(0.99,"},
	}
	for _, c := range cases {
		q := summaryQueries[c.h]
		if !strings.HasPrefix(q, c.want) {
			t.Errorf("query for %s = %q, want prefix %q", c.h, q, c.want)
		}
		if !strings.Contains(q, "daml_sequencer_client_submissions_sequencing_duration_seconds_bucket[5m]") {
			t.Errorf("query for %s must share the sequencer submission-duration histogram; got %q", c.h, q)
		}
		if !strings.Contains(q, "by (le)") {
			t.Errorf("query for %s missing `by (le)` grouping needed by histogram_quantile; got %q", c.h, q)
		}
	}
}

func TestMediatorAvg_UsesSumOverCount(t *testing.T) {
	q := summaryQueries[headlineMediatorAvg]
	base := "daml_sequencer_client_submissions_sequencing_duration_seconds"
	if !strings.Contains(q, base+"_sum") {
		t.Errorf("avg query must rate the histogram's _sum series; got %q", q)
	}
	if !strings.Contains(q, base+"_count") {
		t.Errorf("avg query must divide by the histogram's _count series; got %q", q)
	}
	if !strings.Contains(q, "/") {
		t.Errorf("avg query must be a _sum/_count ratio; got %q", q)
	}
	if strings.Contains(q, "histogram_quantile") {
		t.Errorf("avg query must not use histogram_quantile (that is NaN on +Inf-only histograms); got %q", q)
	}
}
