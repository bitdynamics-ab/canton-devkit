package dar

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bitdynamics-ab/canton-devkit/internal/platform/httpjson"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/registry"
	"github.com/bitdynamics-ab/canton-devkit/internal/platform/stream"
)

type watchHub interface {
	Publish(stream.Event) int
	Subscribe(topics ...string) (<-chan stream.Event, func())
}

const watchPublishMax = 64 << 10

var validWatchEvents = map[string]bool{
	"rebuild_started":  true,
	"rebuild_finished": true,
	"upload_finished":  true,
	"watch_started":    true,
	"watch_stopped":    true,
}

type watchEvent struct {
	Instance string `json:"instance"`
	DarID    string `json:"dar_id,omitempty"`
	Event    string `json:"event"`
	At       int64  `json:"at"`
	Detail   string `json:"detail,omitempty"`
}

func WatchTopic(instance, darID string) string {
	if darID == "" {
		darID = "*"
	}
	return "dar:watch:" + instance + ":" + darID
}

func handleDARWatchPublish(hub watchHub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, watchPublishMax)
		var body watchEvent
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			httpjson.WriteError(w, http.StatusBadRequest, "decode body", err)
			return
		}
		if err := registry.ValidateName(body.Instance); err != nil {
			httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
			return
		}
		if !validWatchEvents[body.Event] {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest,
				"unknown event: "+body.Event,
				"event must be one of rebuild_started, rebuild_finished, upload_finished, watch_started, watch_stopped")
			return
		}
		if body.At == 0 {
			body.At = time.Now().Unix()
		}
		if body.DarID != "" && !isLowerHexPackageID(body.DarID) {
			body.DarID = strings.TrimSpace(body.DarID)
		}

		payload, err := json.Marshal(body)
		if err != nil {
			httpjson.WriteError(w, http.StatusInternalServerError, "marshal event", err)
			return
		}
		hub.Publish(stream.Event{
			SchemaVersion: stream.EventSchemaVersion,
			Topic:         WatchTopic(body.Instance, body.DarID),
			Data:          payload,
		})
		if body.DarID != "" {
			hub.Publish(stream.Event{
				SchemaVersion: stream.EventSchemaVersion,
				Topic:         WatchTopic(body.Instance, ""),
				Data:          payload,
			})
		}
		w.WriteHeader(http.StatusAccepted)
	}
}

func handleDARWatchEvents(hub watchHub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		instance := r.URL.Query().Get("instance")
		dar := r.URL.Query().Get("dar")
		if err := registry.ValidateName(instance); err != nil {
			httpjson.WriteError(w, http.StatusBadRequest, "invalid instance name", err)
			return
		}
		if dar != "" && !isLowerHexPackageID(dar) && dar != "*" {
			httpjson.WriteErrorWithCode(w, http.StatusBadRequest,
				httpjson.ErrCodeInvalidRequest, "invalid dar id")
			return
		}

		flusher, ok := w.(http.Flusher)
		if !ok {
			httpjson.WriteError(w, http.StatusInternalServerError, "streaming unsupported", nil)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/event-stream; charset=utf-8")
		h.Set("Cache-Control", "no-cache, no-transform")
		h.Set("Connection", "keep-alive")
		h.Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		topic := WatchTopic(instance, dar)
		ch, cancel := hub.Subscribe(topic)
		defer cancel()

		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()

		ctx := r.Context()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				if len(ev.Data) == 0 {
					_, _ = w.Write([]byte("data:\n\n"))
				} else {
					for _, line := range strings.Split(strings.TrimRight(string(ev.Data), "\n"), "\n") {
						_, _ = fmt.Fprintf(w, "data: %s\n", line)
					}
					_, _ = w.Write([]byte("\n"))
				}
				flusher.Flush()
			case <-ticker.C:
				_, _ = w.Write([]byte(": keepalive\n\n"))
				flusher.Flush()
			}
		}
	}
}

var _ watchHub = (*stream.Hub)(nil)
