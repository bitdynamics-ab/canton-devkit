//go:build integration

package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"
)

func TestSummaryQueries_LiveProm(t *testing.T) {
	base := os.Getenv("METRICSQ_SMOKE_PROM")
	if base == "" {
		t.Skip("METRICSQ_SMOKE_PROM not set; bring up `canton-devkit localnet up --profile observability` and export it to http://localhost:<prom-port>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	for headline, query := range summaryQueries {
		t.Run(string(headline), func(t *testing.T) {
			t.Parallel()
			n, err := queryResultCount(ctx, base, query)
			if err != nil {
				t.Fatalf("query %q failed: %v", query, err)
			}
			if n == 0 {
				t.Errorf("headline %s returned 0 results — metric name likely drifted upstream. Query: %s", headline, query)
			}
		})
	}
}

func queryResultCount(ctx context.Context, base, query string) (int, error) {
	u := base + "/api/v1/query?" + url.Values{"query": {query}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("prometheus returned %s", resp.Status)
	}
	var body struct {
		Status string `json:"status"`
		Data   struct {
			Result []json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return 0, err
	}
	if body.Status != "success" {
		return 0, fmt.Errorf("prometheus status=%s", body.Status)
	}
	return len(body.Data.Result), nil
}
