package snapshotfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
)

const MaxUpload = 4 << 30

func ParseUpload(w http.ResponseWriter, r *http.Request, maxBytes int64) (name string, ok bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpjson.WriteErrorWithCode(w, http.StatusRequestEntityTooLarge,
				httpjson.ErrCodeRequestTooLarge,
				"snapshot upload exceeds size limit",
				fmt.Sprintf("Max upload is %d MiB.", maxBytes>>20),
			)
			return "", false
		}
		var disk *fs.PathError
		if errors.As(err, &disk) {
			httpjson.WriteError(w, http.StatusInternalServerError, "spool upload", err)
			return "", false
		}
		httpjson.WriteError(w, http.StatusBadRequest, "parse multipart", err)
		return "", false
	}
	name = strings.TrimSpace(r.FormValue("name"))
	if err := registry.ValidateName(name); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
		return "", false
	}
	return name, true
}

func SpoolUpload(w http.ResponseWriter, r *http.Request, maxBytes int64) (src Source, ok bool) {
	file, header, err := r.FormFile("file")
	if err != nil {
		var altErr error
		file, header, altErr = r.FormFile("from")
		if altErr != nil {
			httpjson.WriteError(w, http.StatusBadRequest,
				"missing snapshot upload",
				fmt.Errorf("provide the snapshot tarball as multipart field 'file' (or its alias 'from'): %w", err))
			return Source{}, false
		}
	}
	defer func() { _ = file.Close() }()
	if header.Size == 0 {
		httpjson.WriteError(w, http.StatusBadRequest, "file is empty", nil)
		return Source{}, false
	}

	path, err := spoolToTemp(file, maxBytes)
	if err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "spool upload", err)
		return Source{}, false
	}
	return Source{Path: path, Uploaded: true}, true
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
