package lifecycle

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

func TestInstanceEvents_ShowAFailureThatCameBeforeThePageListened(t *testing.T) {
	for _, tc := range []struct{ name, path, body string }{
		{"create", "/api/instances", `{"name":"early"}`},
		{"up", "/api/instances/early/up", ""},
		{"start", "/api/instances/early/start", ""},
		{"recreate", "/api/instances/early/recreate", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CANTON_DEVKIT_REGISTRY", t.TempDir())
			if tc.name != "create" {
				seedInstance(t, "early", "0.6.4", nil, registry.StatusStopped)
			}
			stubStartPath(t, nil)
			fail := func(prog progress.Progress) {
				prog.FailStep(progress.StepResolveVersion, "failed at once", errors.New("no such version"))
			}
			runUp = func(_ context.Context, prog progress.Progress, _ *UpOptions) int {
				fail(prog)
				return exitcode.ExitUserError
			}
			srv, _ := restartMux(t)
			recreateWork = func(_ context.Context, hub *stream.Hub, name, _ string) {
				fail(progress.NewSSEProgress(hub, name, types.OperationUp))
			}

			resp, err := http.Post(srv.URL+tc.path, "application/json", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("status = %d, want 202", resp.StatusCode)
			}
			waitJobsDrain(t, 5*time.Second)

			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/instances/early/events", nil)
			if err != nil {
				t.Fatal(err)
			}
			events, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = events.Body.Close() }()
			for lines := bufio.NewScanner(events.Body); lines.Scan(); {
				if strings.Contains(lines.Text(), `"kind":"step.failed"`) && strings.Contains(lines.Text(), "failed at once") {
					return
				}
			}
			t.Fatal("the event stream does not tell that the run failed")
		})
	}
}
