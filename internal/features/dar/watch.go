package dar

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/canton/admin"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darbuild"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darfile"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/darops"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	adminproto "github.com/digital-asset/dazl-client/v8/go/api/com/digitalasset/canton/admin/participant/v30"
	"github.com/spf13/cobra"
)

func buildWatch() *cobra.Command {
	var (
		conn      connectFlags
		project   string
		builder   string
		interval  time.Duration
		vet       bool
		publishTo string
	)
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Rebuild and re-upload a Daml project on source change (hot-deploy loop)",
		Long: `Watch a Daml project's source tree and, on every change,
rebuild via dpm/daml and re-upload the resulting DAR to the
targeted participant.

Watch mechanism:
  Polls the source tree (every --interval, default 1s) for changes to
  any .daml or .yaml file (so daml.yaml version bumps are caught too).
  Triggers a build-and-upload when a change is detected. Ctrl-C exits
  cleanly.

The build tool and upload path mirror ` + "`dar build-upload`" + `; see
that command's help for builder selection and connection flags.

Exit codes:
  0  Watch loop exited cleanly (Ctrl-C / context cancelled)
  1  Invalid arguments
  4  Initial build or upload failed`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			proj := project
			if proj == "" {
				wd, err := os.Getwd()
				if err != nil {
					return exitcode.AsExitError(exitcode.ExitUserError)
				}
				proj = wd
			}
			if _, err := os.Stat(filepath.Join(proj, "daml.yaml")); err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(),
					"dar watch: no daml.yaml in %s — pass --project\n", proj)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			tool, err := darbuild.Tool(builder)
			if err != nil {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}

			client, err := conn.connect(ctx)
			if err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "dar watch: %s\n", err)
				return exitcode.AsExitError(exitcode.ExitUserError)
			}
			defer func() { _ = client.Close() }()

			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Watching %s every %s — Ctrl-C to stop\n", proj, interval)

			pub := newWatchPublisher(publishTo, conn.Instance)
			pub.emit(ctx, "watch_started", "", proj, cmd.ErrOrStderr())
			defer pub.emit(context.Background(), "watch_stopped", "", "", cmd.ErrOrStderr())

			lastHash, err := buildAndUploadWithPublish(ctx, tool, proj, client, conn.synchronizers, vet, pub, cmd.OutOrStdout(), cmd.ErrOrStderr())
			if err != nil && ctx.Err() == nil {
				return exitcode.AsExitError(exitcode.ExitRuntimeFailure)
			}

			tick := time.NewTicker(interval)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					_, _ = fmt.Fprintln(cmd.OutOrStdout(), "watch exiting.")
					return nil
				case <-tick.C:
					curHash, err := hashSources(proj)
					if err != nil {
						_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "watch: hash sources: %s\n", err)
						continue
					}
					if curHash == lastHash {
						continue
					}
					_, _ = fmt.Fprintln(cmd.OutOrStdout(), "source changed; rebuilding...")
					if newHash, err := buildAndUploadWithPublish(ctx, tool, proj, client, conn.synchronizers, vet, pub,
						cmd.OutOrStdout(), cmd.ErrOrStderr()); err == nil {
						lastHash = newHash
					}
				}
			}
		},
	}
	conn.register(cmd)
	cmd.Flags().StringVar(&project, "project", "", "Daml project root (dir containing daml.yaml). Defaults to cwd.")
	cmd.Flags().StringVar(&builder, "builder", "auto", "Build tool: auto, dpm, or daml.")
	cmd.Flags().DurationVar(&interval, "interval", time.Second, "Polling interval for source changes.")
	cmd.Flags().BoolVar(&vet, "vet", true, "Vet packages on each upload.")
	cmd.Flags().StringVar(&publishTo, "publish-to", "", "Base URL of a running DevKit Web UI for hot-deploy events, for example http://127.0.0.1:7777.")
	return cmd
}

type watchPublisher struct {
	baseURL  string
	instance string
	client   *http.Client
}

func newWatchPublisher(baseURL, instance string) *watchPublisher {
	if baseURL == "" || instance == "" {
		return nil
	}
	return &watchPublisher{
		baseURL:  strings.TrimRight(baseURL, "/"),
		instance: instance,
		client:   &http.Client{Timeout: 2 * time.Second},
	}
}

func (p *watchPublisher) emit(ctx context.Context, event, darID, detail string, errw io.Writer) {
	if p == nil {
		return
	}
	body, _ := json.Marshal(map[string]any{
		"instance": p.instance,
		"dar_id":   darID,
		"event":    event,
		"at":       time.Now().Unix(),
		"detail":   detail,
	})
	req, err := http.NewRequestWithContext(ctx, "POST",
		p.baseURL+"/api/dar/watch/publish", bytes.NewReader(body))
	if err != nil {
		_, _ = fmt.Fprintf(errw, "watch publish: build request: %s\n", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", p.baseURL)
	resp, err := p.client.Do(req)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "watch publish: %s (UI may not be running; events disabled)\n", err)
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		_, _ = fmt.Fprintf(errw, "watch publish: UI returned %d\n", resp.StatusCode)
	}
}

func buildAndUploadWithPublish(
	ctx context.Context,
	tool, project string,
	client *admin.Client,
	on darops.Synchronizers,
	vet bool,
	pub *watchPublisher,
	out io.Writer,
	errw io.Writer,
) (string, error) {
	pub.emit(ctx, "rebuild_started", "", "", errw)

	hash, err := hashSources(project)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "watch: hash sources: %s\n", err)
		return "", err
	}

	darPath, err := runBuildCtx(ctx, tool, project, errw)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "build failed: %s\n", err)
		pub.emit(ctx, "rebuild_finished", "", "build failed: "+err.Error(), errw)
		return "", err
	}
	pub.emit(ctx, "rebuild_finished", "", filepath.Base(darPath), errw)

	data, err := darfile.ReadDARFile(darPath)
	if err != nil {
		_, _ = fmt.Fprintf(errw, "read DAR %s: %s\n", darPath, err)
		return "", err
	}
	ids, err := darops.Upload(ctx, client.Package, &adminproto.UploadDarRequest{
		Dars:           []*adminproto.UploadDarRequest_UploadDarData{{Bytes: data}},
		VetAllPackages: vet,
	}, on)
	for _, id := range ids {
		_, _ = fmt.Fprintf(out, "uploaded: %s\n", id)
	}
	if err != nil {
		_, _ = fmt.Fprintf(errw, "upload failed: %s\n", err)
		pub.emit(ctx, "upload_finished", "", "upload failed: "+err.Error(), errw)
		return "", err
	}
	firstID := ""
	if len(ids) > 0 {
		firstID = ids[0]
	}
	pub.emit(ctx, "upload_finished", firstID, filepath.Base(darPath), errw)
	return hash, nil
}

func runBuildCtx(ctx context.Context, tool, project string, stderr io.Writer) (string, error) {
	c := exec.CommandContext(ctx, tool, "build")
	c.Dir = project
	c.Env = darbuild.Env()
	c.Stderr = stderr
	if err := c.Run(); err != nil {
		return "", err
	}
	matches, _ := filepath.Glob(filepath.Join(project, ".daml", "dist", "*.dar"))
	if len(matches) == 0 {
		return "", fmt.Errorf("no DAR produced in .daml/dist/")
	}
	newest := matches[0]
	newestStat, _ := os.Stat(newest)
	for _, m := range matches[1:] {
		st, _ := os.Stat(m)
		if newestStat == nil || (st != nil && st.ModTime().After(newestStat.ModTime())) {
			newest = m
			newestStat = st
		}
	}
	return strings.TrimSpace(newest), nil
}

func hashSources(root string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			base := filepath.Base(path)
			if base == ".daml" || base == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !isWatchedSource(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(h, "%s|%d|%d\n", path, info.Size(), info.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func isWatchedSource(name string) bool {
	return strings.HasSuffix(name, ".daml") ||
		strings.HasSuffix(name, ".yaml") ||
		strings.HasSuffix(name, ".yml")
}
