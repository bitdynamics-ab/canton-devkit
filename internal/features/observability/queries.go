package observability

import "strings"

type headline string

const (
	headlineLedgerTPS    headline = "ledger_tps_5m"
	headlineMediatorAvg  headline = "mediator_avg_seconds"
	headlineMediatorP50  headline = "mediator_p50_seconds"
	headlineMediatorP95  headline = "mediator_p95_seconds"
	headlineMediatorP99  headline = "mediator_p99_seconds"
	headlineHeapUsed     headline = "jvm_heap_used_bytes"
	headlinePostgresConn headline = "postgres_conn_count"
)

var summaryQueries = summaryQueriesFor("")

func summaryQueriesFor(instance string) map[headline]string {
	sel := func(metric, extra string) string {
		var matchers []string
		if instance != "" {
			matchers = append(matchers, `instance="`+instance+`"`)
		}
		if extra != "" {
			matchers = append(matchers, extra)
		}
		if len(matchers) == 0 {
			return metric
		}
		return metric + "{" + strings.Join(matchers, ",") + "}"
	}
	const (
		bucket = "daml_sequencer_client_submissions_sequencing_duration_seconds_bucket"
		sumM   = "daml_sequencer_client_submissions_sequencing_duration_seconds_sum"
		countM = "daml_sequencer_client_submissions_sequencing_duration_seconds_count"
	)
	return map[headline]string{
		headlineLedgerTPS:    "sum(rate(" + sel("daml_participant_api_indexer_updates", "") + "[5m])) or vector(0)",
		headlineMediatorAvg:  "sum(rate(" + sel(sumM, "") + "[5m])) / sum(rate(" + sel(countM, "") + "[5m]))",
		headlineMediatorP50:  "histogram_quantile(0.50, sum(rate(" + sel(bucket, "") + "[5m])) by (le))",
		headlineMediatorP95:  "histogram_quantile(0.95, sum(rate(" + sel(bucket, "") + "[5m])) by (le))",
		headlineMediatorP99:  "histogram_quantile(0.99, sum(rate(" + sel(bucket, "") + "[5m])) by (le))",
		headlineHeapUsed:     "sum(" + sel("jvm_memory_used_bytes", `jvm_memory_type="heap"`) + ")",
		headlinePostgresConn: "sum(" + sel("db_client_connections_usage", `state="used"`) + ")",
	}
}

const schemaVersion = 1
