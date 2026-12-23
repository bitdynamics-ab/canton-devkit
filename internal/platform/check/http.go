package check

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/api/types"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
)

func Selectors(values []string) []string {
	var out []string
	for _, v := range values {
		for _, s := range strings.Split(v, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func ResponseFormat(w http.ResponseWriter, r *http.Request) (string, bool) {
	switch f := r.URL.Query().Get("format"); f {
	case "", FormatJSON:
		return FormatJSON, true
	case FormatJUnit:
		return f, true
	default:
		httpjson.WriteError(w, http.StatusBadRequest, "format must be json or junit (got "+f+")", nil)
		return "", false
	}
}

func Respond(w http.ResponseWriter, format, title string, report types.CheckReport) {
	if format != FormatJUnit {
		httpjson.WriteJSON(w, http.StatusOK, report)
		return
	}
	var b bytes.Buffer
	if err := WriteJUnit(&b, report, Output{Title: title}); err != nil {
		httpjson.WriteError(w, http.StatusInternalServerError, "write the JUnit report", err)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b.Bytes())
}
