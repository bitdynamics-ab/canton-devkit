package observability

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/e2e/harness"
)

const (
	name          = "e2e-obs"
	sharedProject = "canton-devkit-observability"
	readyTimeout  = 5 * time.Minute
	scrapeTimeout = 2 * time.Minute
)

type status struct {
	OwnPrometheus bool   `json:"prometheus"`
	OwnGrafana    bool   `json:"grafana"`
	Shared        bool   `json:"shared"`
	GrafanaURL    string `json:"grafana_url"`
}

func TestObservabilityShared(t *testing.T) {
	h := harness.New(t, "observability-shared")
	var versions struct {
		Versions []harness.CatalogueVersion `json:"versions"`
	}
	h.CLI("localnet", "versions", "--offline", "--format", "json").Decode(h, &versions)
	h.SelectVersion(versions.Versions)

	project, shared := h.Project("canton-"+name), h.Project(sharedProject)
	h.Cleanup(func() {
		if h.Failed() {
			project.SaveLogs()
		}
		h.TryCLI("localnet", "remove", name, "--force")
	})

	var up *harness.Result
	var prometheus string
	h.Step("up starts the shared stack and no per-instance one", func() {
		up = h.CLI("localnet", "up", name, "--version", h.Version,
			"--profile", "observability", "--observability-mode", "shared")
		services := project.RequireHealthy(readyTimeout)
		for _, sidecar := range []string{"prometheus", "grafana"} {
			if _, ok := services[sidecar]; ok {
				h.Fatalf("shared mode also started a per-instance %s", sidecar)
			}
		}
		stack := shared.RequireAll("running")
		if len(stack) != 2 || stack["grafana"].ID == "" {
			h.Fatalf("shared stack runs %v, want Prometheus and Grafana", stack)
		}
		published := h.Docker("port", stack["prometheus"].ID, "9090/tcp")
		prometheus, _, _ = strings.Cut(strings.TrimSpace(published), "\n")
	})

	h.Step("status reports the shared stack", func() {
		call := h.CLI("localnet", "observability", "status", "--name", name, "--format", "json")
		var got status
		call.Decode(h, &got)
		if !got.Shared || got.OwnPrometheus || got.OwnGrafana {
			h.Fatalf("observability status: %+v", got)
		}
		grafana, err := url.Parse(got.GrafanaURL)
		h.Must(err)
		h.Must(harness.ProbeHTTP(got.GrafanaURL))
		h.Must(harness.ProbeHTTP("http://" + grafana.Host + "/api/health"))
		call.Verified("reports the shared stack and a Grafana that answers")
	})

	h.Step("Prometheus scrapes this LocalNet", func() {
		query := url.QueryEscape(fmt.Sprintf("up{instance=%q}", name))
		target := fmt.Sprintf("http://%s/api/v1/query?query=%s", prometheus, query)
		h.Eventually(scrapeTimeout, "every scrape target is up", func() error {
			body, err := harness.GetHTTP(target)
			if err != nil {
				return err
			}
			return targetsUp(body)
		})
		up.Verified("the shared Prometheus scrapes this LocalNet")
	})

	h.Step("removing the last LocalNet stops the shared stack", func() {
		call := h.CLI("localnet", "remove", name, "--force")
		if left := len(project.Containers()) + len(shared.Containers()); left != 0 {
			h.Fatalf("%d containers left", left)
		}
		if networks := project.Networks(); len(networks) != 0 {
			h.Fatalf("networks left: %v", networks)
		}
		call.Verified("the shared stack stops with its last LocalNet")
	})
}

func targetsUp(body []byte) error {
	var response struct {
		Data struct {
			Result []struct {
				Metric map[string]string  `json:"metric"`
				Value  [2]json.RawMessage `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return err
	}
	if len(response.Data.Result) == 0 {
		return fmt.Errorf("no scrape targets")
	}
	for _, target := range response.Data.Result {
		if value := string(target.Value[1]); value != `"1"` {
			return fmt.Errorf("target %v is %s", target.Metric, value)
		}
	}
	return nil
}

func TestTargetsUp(t *testing.T) {
	for body, ok := range map[string]bool{
		`{"data":{"result":[{"metric":{"job":"canton"},"value":[1,"1"]}]}}`:                          true,
		`{"data":{"result":[{"metric":{},"value":[1,"1"]},{"metric":{"job":"x"},"value":[1,"0"]}]}}`: false,
		`{"data":{"result":[]}}`: false,
		`oops`:                   false,
	} {
		if err := targetsUp([]byte(body)); (err == nil) != ok {
			t.Errorf("%s: %v", body, err)
		}
	}
}
