package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/docker"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/participants"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

var uiProbePortKeys = []string{"app_user_ui", "app_provider_ui", "sv_ui"}

func portServed(key string, ps []registry.Participant) bool {
	return !slices.Contains(uiProbePortKeys, key) || slices.ContainsFunc(ps, func(p registry.Participant) bool { return p.UIPortKey == key })
}

const (
	uiProbeTimeout   = 2 * time.Second
	staleOverlayNote = "; stale loopback-ports.yaml from an older DevKit detected"
)

var uiProbeFn func(ctx context.Context, rawURL, hostHeader string) error

var uiProbeClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func defaultUIProbe(ctx context.Context, rawURL, hostHeader string) error {
	_, err := uiPageStatus(ctx, rawURL, hostHeader)
	return err
}

func uiPageStatus(ctx context.Context, rawURL, hostHeader string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, uiProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	if hostHeader != "" {
		req.Host = hostHeader
	}
	resp, err := uiProbeClient.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

func probeUIEndpoints(ctx context.Context, s *registry.State, endpoints []types.Endpoint) {
	probe := uiProbeFn
	if probe == nil {
		probe = defaultUIProbe
	}

	uiPorts := make(map[int]bool, len(uiProbePortKeys))
	for _, k := range uiProbePortKeys {
		if p := s.Ports[k]; p > 0 {
			uiPorts[p] = true
		}
	}
	if len(uiPorts) == 0 {
		return
	}

	staleOverlay := hasStaleLoopbackOverlay(s.DataDir)

	var wg sync.WaitGroup
	for i := range endpoints {
		e := &endpoints[i]
		if e.Scheme != "http" || !uiPorts[e.Port] {
			continue
		}
		host := walletVHostForKey(e.Key, s.Name, participants.List(s))
		dialURL := fmt.Sprintf("http://localhost:%d", e.Port)
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := probe(ctx, dialURL, host)
			if err == nil {
				e.Reachability = types.ReachabilityOK
				return
			}
			e.Reachability = types.ReachabilityUnreachable
			e.ReachabilityDetail = uiProbeErrorDetail(err)
			if staleOverlay {
				e.ReachabilityDetail += staleOverlayNote
			}
		}()
	}
	wg.Wait()
}

func uiProbeErrorDetail(err error) string {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		err = uerr.Err
	}
	switch {
	case errors.Is(err, io.EOF), errors.Is(err, syscall.ECONNRESET), closedBeforeRequest(err):
		return "connection accepted but no HTTP response (empty reply)"
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf("no HTTP response within %s", uiProbeTimeout)
	default:
		return err.Error()
	}
}

func closedBeforeRequest(err error) bool {
	return strings.HasSuffix(err.Error(), "server closed idle connection")
}

const uiReachabilityCheckName = "UI ports reachability (running instances)"

func UIReachabilityCheck(ctx context.Context) docker.CheckResult {
	idx, err := registry.ReadIndex()
	if err != nil {
		return docker.CheckResult{
			Name:   uiReachabilityCheckName,
			Status: docker.StatusSkipped,
			Detail: "instance registry unreadable: " + err.Error(),
		}
	}
	probe := uiProbeFn
	if probe == nil {
		probe = defaultUIProbe
	}

	type uiTarget struct {
		instance string
		key      string
		url      string
		host     string
		stale    bool
		detail   string
	}
	var targets []uiTarget
	running := 0
	for _, e := range idx.Entries {
		if e.Status != registry.StatusRunning {
			continue
		}
		s, rerr := registry.Read(e.Name)
		if rerr != nil {
			continue
		}
		running++
		stale := hasStaleLoopbackOverlay(s.DataDir)
		ps := participants.List(s)
		for _, key := range uiProbePortKeys {
			if port := s.Ports[key]; port > 0 && portServed(key, ps) {
				host := walletVHostForKey(key, e.Name, ps)
				targets = append(targets, uiTarget{
					instance: e.Name,
					key:      key,
					url:      fmt.Sprintf("http://localhost:%d", port),
					host:     host,
					stale:    stale,
				})
			}
		}
	}

	switch {
	case running == 0:
		return docker.CheckResult{
			Name:   uiReachabilityCheckName,
			Status: docker.StatusSkipped,
			Detail: "no running LocalNet instances",
		}
	case len(targets) == 0:
		return docker.CheckResult{
			Name:   uiReachabilityCheckName,
			Status: docker.StatusSkipped,
			Detail: "running instances record no UI ports",
		}
	}

	var wg sync.WaitGroup
	for i := range targets {
		t := &targets[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			if perr := probe(ctx, t.url, t.host); perr != nil {
				t.detail = uiProbeErrorDetail(perr)
			}
		}()
	}
	wg.Wait()

	var brokenParts []string
	brokenInstances := make([]string, 0, running)
	seenInstance := map[string]bool{}
	staleSeen := false
	for _, t := range targets {
		if t.detail == "" {
			continue
		}
		brokenParts = append(brokenParts, fmt.Sprintf("%s/%s (%s): %s", t.instance, t.key, t.url, t.detail))
		staleSeen = staleSeen || t.stale
		if !seenInstance[t.instance] {
			seenInstance[t.instance] = true
			brokenInstances = append(brokenInstances, t.instance)
		}
	}
	if len(brokenParts) == 0 {
		return docker.CheckResult{
			Name:   uiReachabilityCheckName,
			Status: docker.StatusOK,
			Detail: fmt.Sprintf("%d UI endpoint%s answering HTTP across %d running instance%s",
				len(targets), pluralS(len(targets)), running, pluralS(running)),
		}
	}

	detail := fmt.Sprintf("%d of %d UI endpoint%s not serving HTTP — %s",
		len(brokenParts), len(targets), pluralS(len(targets)),
		strings.Join(brokenParts, "; "))
	if staleSeen {
		detail += " — stale loopback-ports.yaml from an older DevKit detected"
	}
	var remediation strings.Builder
	remediation.WriteString("The port accepts TCP but nothing answers HTTP — usually a stale port overlay generated by an older DevKit.\n")
	for _, name := range brokenInstances {
		fmt.Fprintf(&remediation, "Re-run `dpm localnet up %s` (or Recreate in the Web UI) to regenerate its overlays.\n", name)
	}
	return docker.CheckResult{
		Name:        uiReachabilityCheckName,
		Status:      docker.StatusWarn,
		Detail:      detail,
		Remediation: remediation.String(),
	}
}

func hasStaleLoopbackOverlay(dataDir string) bool {
	if dataDir == "" {
		return false
	}
	buf, err := os.ReadFile(filepath.Join(dataDir, "loopback-ports.yaml"))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(buf), "\n") {
		for _, p := range []string{":2000\"", ":3000\"", ":4000\""} {
			if strings.Contains(line, p) {
				return true
			}
		}
	}
	return false
}
