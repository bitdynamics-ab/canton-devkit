package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/invocation"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/exitcode"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/progress"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

const restoreUploadMax = 4 << 30

const snapshotTimeout = 10 * time.Minute

const restoreTimeout = 10 * time.Minute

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
					"Run `"+invocation.Name()+" localnet list` to see available instances.",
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
		r.Body = http.MaxBytesReader(w, r.Body, restoreUploadMax)
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				httpjson.WriteErrorWithCode(w, http.StatusRequestEntityTooLarge,
					httpjson.ErrCodeRequestTooLarge,
					"snapshot upload exceeds size limit",
					fmt.Sprintf("Max upload is %d MiB.", restoreUploadMax>>20),
				)
				return
			}
			httpjson.WriteError(w, http.StatusBadRequest, "parse multipart", err)
			return
		}

		name := strings.TrimSpace(r.FormValue("name"))
		force := r.FormValue("force") == "true"
		if err := registry.ValidateName(name); err != nil {
			httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
			return
		}

		file, header, err := r.FormFile("file")
		if err != nil {
			var altErr error
			file, header, altErr = r.FormFile("from")
			if altErr != nil {
				httpjson.WriteError(w, http.StatusBadRequest,
					"missing snapshot upload",
					fmt.Errorf("provide the snapshot tarball as multipart field 'file' (or its alias 'from'): %w", err))
				return
			}
		}
		defer func() { _ = file.Close() }()
		if header.Size == 0 {
			httpjson.WriteError(w, http.StatusBadRequest, "file is empty", nil)
			return
		}

		tmpPath, err := spoolToTemp(file, restoreUploadMax)
		if err != nil {
			httpjson.WriteError(w, http.StatusInternalServerError, "spool upload", err)
			return
		}
		defer func() { _ = os.Remove(tmpPath) }()

		var errBuf bytes.Buffer
		ctx, cancel := context.WithTimeout(r.Context(), restoreTimeout)
		defer cancel()
		prog, finish := progress.StartOperation(hub, name, types.OperationRestore, &errBuf, deps.JobActive(name))
		exit := runRestoreWithProgress(ctx, prog, deps, name, tmpPath, force)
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

		httpjson.WriteJSON(w, http.StatusOK, map[string]any{
			"name":     name,
			"restored": true,
		})
	}
}

func spoolToTemp(r multipart.File, cap int64) (string, error) {
	tmp, err := os.CreateTemp("", "dpm-restore-*.tgz")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	written, copyErr := io.Copy(tmp, io.LimitReader(r, cap+1))
	closeErr := tmp.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return "", copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", closeErr
	}
	if written > cap {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("upload exceeds %d-byte ceiling", cap)
	}
	return filepath.Clean(tmpPath), nil
}
