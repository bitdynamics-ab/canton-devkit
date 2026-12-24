package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/snapshotfile"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

const snapshotTimeout = 10 * time.Minute

const restoreTimeout = 6 * time.Hour

func Mount(mux *http.ServeMux, hub *stream.Hub, deps Deps) {
	mux.HandleFunc("POST /api/instances/{name}/snapshot", handleSnapshot(hub, deps))
	mux.HandleFunc("POST /api/instances/restore", handleRestore(hub, deps))
}

func handleSnapshot(hub *stream.Hub, deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := registry.ValidateName(name); err != nil {
			httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
			return
		}
		_, err := registry.Read(name)
		if err != nil {
			if errors.Is(err, registry.ErrNotFound) {
				httpjson.WriteErrorWithCode(w, http.StatusNotFound,
					"INSTANCE_NOT_FOUND",
					"instance not registered",
					"Run `dpm localnet list` to see available instances.",
				)
				return
			}
			httpjson.WriteError(w, http.StatusInternalServerError, "read registry", err)
			return
		}

		tmp, err := os.CreateTemp("", "dpm-snapshot-*.tgz")
		if err != nil {
			httpjson.WriteError(w, http.StatusInternalServerError, "create temp", err)
			return
		}
		tmpPath := tmp.Name()
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		defer func() { _ = os.Remove(tmpPath) }()

		var errBuf bytes.Buffer
		ctx, cancel := context.WithTimeout(r.Context(), snapshotTimeout)
		defer cancel()
		prog, finish := progress.StartOperation(hub, name, types.OperationSnapshot, &errBuf, deps.JobActive(name))
		exit := runSnapshotWithProgress(ctx, prog, name, tmpPath)
		finish()
		if exit != exitcode.ExitSuccess {
			status := http.StatusInternalServerError
			if exit == exitcode.ExitUserError {
				status = http.StatusBadRequest
			}
			httpjson.WriteError(w, status,
				"snapshot failed", errors.New(strings.TrimSpace(errBuf.String())))
			return
		}

		f, err := os.Open(tmpPath)
		if err != nil {
			httpjson.WriteError(w, http.StatusInternalServerError, "open snapshot", err)
			return
		}
		defer func() { _ = f.Close() }()
		stat, err := f.Stat()
		if err != nil {
			httpjson.WriteError(w, http.StatusInternalServerError, "stat snapshot", err)
			return
		}

		filename := fmt.Sprintf("%s-%s.tgz", name, time.Now().UTC().Format("2006-01-02T150405Z"))
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition",
			fmt.Sprintf(`attachment; filename=%q`, filename))
		w.Header().Set("Content-Length", strconv.FormatInt(stat.Size(), 10))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, f)
	}
}

func handleRestore(hub *stream.Hub, deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name, ok := snapshotfile.ParseUpload(w, r, snapshotfile.MaxUpload)
		if !ok {
			return
		}
		force := r.FormValue("force") == "true"
		src, ok := snapshotfile.SpoolUpload(w, r, snapshotfile.MaxUpload)
		if !ok {
			return
		}
		defer func() { _ = os.Remove(src.Path) }()

		var errBuf bytes.Buffer
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), restoreTimeout)
		defer cancel()
		prog, finish := progress.StartOperation(hub, name, types.OperationRestore, &errBuf, deps.JobActive(name))
		restored, exit := restoreInstance(ctx, prog, deps, name, src, force)
		finish()
		if exit != exitcode.ExitSuccess {
			status := http.StatusInternalServerError
			if exit == exitcode.ExitUserError {
				status = http.StatusBadRequest
			}
			httpjson.WriteError(w, status, "restore failed",
				errors.New(strings.TrimSpace(errBuf.String())))
			return
		}

		body := map[string]any{
			"name":     name,
			"restored": true,
		}
		if change := restored.configChange(); change != "" {
			body["config"] = change
		}
		httpjson.WriteJSON(w, http.StatusOK, body)
	}
}
