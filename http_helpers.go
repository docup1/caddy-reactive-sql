package reactivesql

import (
	"fmt"
	"net/http"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/docup1/caddy-reactive-sql/internal/registry"
)

type Event = registry.Event

func requestID(r *http.Request) string {
	if replacer, ok := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer); ok {
		if value, found := replacer.Get("http.request.uuid"); found {
			if id, ok := value.(string); ok && id != "" {
				return id
			}
		}
	}
	return "unknown"
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, event Event, timeout time.Duration) bool {
	if timeout > 0 {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout))
	}
	if event.Kind != "" {
		if _, err := fmt.Fprintf(w, "event: %s\n", event.Kind); err != nil {
			return false
		}
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", event.Data); err != nil {
		return false
	}
	flusher.Flush()
	return true
}

func writeHeartbeat(w http.ResponseWriter, flusher http.Flusher, timeout time.Duration) bool {
	if timeout > 0 {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout))
	}
	if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
		return false
	}
	flusher.Flush()
	return true
}

func unique(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
