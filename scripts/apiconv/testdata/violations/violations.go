// Package violations is apiconv's fixture: one response per rule the checker
// enforces, plus responses it must accept.
package violations

import (
	"encoding/json"
	"net/http"
	sc "strconv"
	"strings"
	"time"
)

// writeJSON is the response writer apiconv inspects, as in the api package.
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// List mirrors dto.List.
type List[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total"`
}

// Row is a well-formed element.
type Row struct {
	ID       int    `json:"id"`
	NodeName string `json:"node_name,omitempty"`
	Skipped  string `json:"-"`
	internal int
}

// Bad has one untagged field and one PascalCase-tagged field.
type Bad struct {
	Untagged string
	Pascal   int `json:"PascalCase"`
}

// Opaque has fields whose content its types do not show.
type Opaque struct {
	Extra any             `json:"extra"`
	Raw   json.RawMessage `json:"raw"`
	Named string          `json:"named"`
}

// Custom chooses its own encoding, so its field names are not inspected.
type Custom struct {
	Whatever int
}

func (Custom) MarshalJSON() ([]byte, error) { return []byte(`{"custom":1}`), nil }

func listEnvelope(w http.ResponseWriter) { writeJSON(w, 200, List[Row]{Items: []Row{}}) }

func bareSlice(w http.ResponseWriter) { writeJSON(w, 200, []Row{}) }

func rawBytes(w http.ResponseWriter) { writeJSON(w, 200, []byte("{}")) }

func badFields(w http.ResponseWriter) { writeJSON(w, 200, &Bad{}) }

func mapKeys(w http.ResponseWriter) {
	writeJSON(w, 200, map[string]any{"ok_key": 1, "BadKey": 2})
}

func opaque(w http.ResponseWriter) { writeJSON(w, 200, Opaque{}) }

func custom(w http.ResponseWriter) { writeJSON(w, 200, Custom{}) }

func parseUint(s string) uint {
	v, _ := sc.ParseUint(s, 10, 64)
	return uint(v)
}

func writeProductError(w http.ResponseWriter, status int, code, fallback string, params map[string]any) {
	writeJSON(w, status, map[string]any{"code": code, "fallback": fallback, "params": params})
}

func badBoundary(w http.ResponseWriter, r *http.Request) {
	rawLimit := strings.TrimSpace(r.URL.Query().Get("limit"))
	limit, _ := sc.Atoi(rawLimit)
	var offset, _ = sc.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	dur, _ := time.ParseDuration(r.URL.Query().Get("window"))
	id := parseUint(r.URL.Query().Get("storage_id"))
	writeProductError(w, 400, "FIELD_INVALID", "bad", map[string]any{"field": "CreateRequest.ModelID"})
	params := map[string]any{}
	params["field"] = "ModelID"
	writeProductError(w, 400, "FIELD_INVALID", "bad", params)
	writeJSON(w, 200, map[string]any{"limit": limit, "offset": offset, "dur": dur.String(), "id": id})
}

var pkgLevelHandler = func(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	raw := q.Get("size")
	n, _ := sc.ParseUint(raw, 10, 64)
	writeJSON(w, 200, map[string]any{"size": n})
}
