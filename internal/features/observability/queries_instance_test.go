package observability

import "testing"

func TestSummaryQueriesFor_Unscoped(t *testing.T) {
	want := map[headline]string{
		headlineLedgerTPS:    "sum(rate(daml_participant_api_indexer_updates[5m])) or vector(0)",
		headlineMediatorAvg:  "sum(rate(daml_sequencer_client_submissions_sequencing_duration_seconds_sum[5m])) / sum(rate(daml_sequencer_client_submissions_sequencing_duration_seconds_count[5m]))",
		headlineMediatorP50:  "histogram_quantile(0.50, sum(rate(daml_sequencer_client_submissions_sequencing_duration_seconds_bucket[5m])) by (le))",
		headlineMediatorP95:  "histogram_quantile(0.95, sum(rate(daml_sequencer_client_submissions_sequencing_duration_seconds_bucket[5m])) by (le))",
		headlineMediatorP99:  "histogram_quantile(0.99, sum(rate(daml_sequencer_client_submissions_sequencing_duration_seconds_bucket[5m])) by (le))",
		headlineHeapUsed:     `sum(jvm_memory_used_bytes{jvm_memory_type="heap"})`,
		headlinePostgresConn: `sum(db_client_connections_usage{state="used"})`,
	}
	got := summaryQueriesFor("")
	for k, w := range want {
		if got[k] != w {
			t.Errorf("SummaryQueriesFor(\"\")[%s] =\n  %q\nwant\n  %q", k, got[k], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("query count = %d, want %d", len(got), len(want))
	}
}

func TestSummaryQueriesFor_Scoped(t *testing.T) {
	got := summaryQueriesFor("demo")
	cases := map[headline]string{
		headlineLedgerTPS:    `sum(rate(daml_participant_api_indexer_updates{instance="demo"}[5m])) or vector(0)`,
		headlineMediatorP95:  `histogram_quantile(0.95, sum(rate(daml_sequencer_client_submissions_sequencing_duration_seconds_bucket{instance="demo"}[5m])) by (le))`,
		headlineMediatorAvg:  `sum(rate(daml_sequencer_client_submissions_sequencing_duration_seconds_sum{instance="demo"}[5m])) / sum(rate(daml_sequencer_client_submissions_sequencing_duration_seconds_count{instance="demo"}[5m]))`,
		headlineHeapUsed:     `sum(jvm_memory_used_bytes{instance="demo",jvm_memory_type="heap"})`,
		headlinePostgresConn: `sum(db_client_connections_usage{instance="demo",state="used"})`,
	}
	for k, w := range cases {
		if got[k] != w {
			t.Errorf("SummaryQueriesFor(\"demo\")[%s] =\n  %q\nwant\n  %q", k, got[k], w)
		}
	}
}
