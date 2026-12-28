// Package clean is apiconv's fixture of responses that follow every
// convention: it must yield no violation and no opaque field.
package clean

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// List mirrors dto.List.
type List[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total"`
}

// Node is a well-formed element with a nested struct.
type Node struct {
	UUID   string            `json:"uuid"`
	GPUs   []GPU             `json:"gpus"`
	Labels map[string]string `json:"labels,omitempty"`
}

// GPU is Node's nested element.
type GPU struct {
	Index    int   `json:"index"`
	MemoryMB int64 `json:"memory_mb"`
}

func nodes(w http.ResponseWriter) { writeJSON(w, 200, List[Node]{Items: []Node{}}) }

func node(w http.ResponseWriter) { writeJSON(w, 200, &Node{}) }

func status(w http.ResponseWriter) { writeJSON(w, 200, map[string]string{"status": "ok"}) }

func parseUint(s string) uint {
	v, _ := strconv.ParseUint(s, 10, 64)
	return uint(v)
}

func writeProductError(w http.ResponseWriter, status int, code, fallback string, params map[string]any) {
	writeJSON(w, status, map[string]any{"code": code, "fallback": fallback, "params": params})
}

func validBoundary(w http.ResponseWriter, r *http.Request) {
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if _, err := strconv.Atoi(raw); err != nil {
			writeProductError(w, 400, "FIELD_INVALID", "invalid", map[string]any{"field": "limit"})
			return
		}
	}
	if raw := r.URL.Query().Get("timeout"); raw != "" {
		if _, err := time.ParseDuration(raw); err != nil {
			params := map[string]any{"field": "nodes[0].timeout"}
			writeProductError(w, 400, "FIELD_INVALID", "invalid", params)
			return
		}
	}
	// Non-error maps are not flagged by error_field_name.
	_ = map[string]string{"field": "Display Name"}
	_ = map[string]any{"field": "ModelID"}
	// Non-query strings (e.g. path params or internal text) are allowed.
	_ = parseUint(r.PathValue("id"))
	port, _ := strconv.Atoi(r.PathValue("port"))
	writeJSON(w, 200, map[string]any{"port": port})
}
