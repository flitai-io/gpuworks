package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Log severity levels accepted by the logs API; the filter is >= semantics
// (level=warn matches warn, error and fatal).
const (
	logLevelDebug = "debug"
	logLevelInfo  = "info"
	logLevelWarn  = "warn"
	logLevelError = "error"
	logLevelFatal = "fatal"
)

// Log sources accepted by the logs API. Instance logs are the default view;
// node/agent/server are infrastructure logs.
const (
	logSourceInstance = "instance"
	logSourceNode     = "node"
	logSourceAgent    = "agent"
	logSourceServer   = "server"
)

var logLevels = map[string]bool{logLevelDebug: true, logLevelInfo: true, logLevelWarn: true, logLevelError: true, logLevelFatal: true}
var logSources = map[string]bool{logSourceInstance: true, logSourceNode: true, logSourceAgent: true, logSourceServer: true}

// LogEntry is one line as served over the wire.
type LogEntry struct {
	// ID is the line's row in the logs of the member that keeps it: a line
	// is named by its member and ID.
	ID       int64  `json:"id"`
	Instance string `json:"instance"`
	Node     string `json:"node"`
	Level    string `json:"level"`
	Source   string `json:"source"`
	TimeMS   int64  `json:"time_ms"`
	Line     string `json:"line"`
	// Member names the control-plane member that keeps the line; absent on
	// a single server. A context window around the line names it back.
	Member string `json:"member,omitempty"`
}

// LogsPage is one newest-first page of log lines with optional totals.
type LogsPage struct {
	Items       []LogEntry `json:"items"`
	Total       int64      `json:"total,omitempty"`
	TotalCapped bool       `json:"total_capped,omitempty"`
	// Truncated marks a page with more matching rows behind it - the
	// store's own call (logstore.Result.Truncated), surfaced as
	// X-Logs-Truncated. On a control-plane cluster a page can hold fewer
	// rows than asked for and still be truncated: every member's rows are
	// merged in time order up to where some member's next rows are not yet
	// read.
	Truncated bool `json:"truncated,omitempty"`
	// Cursor asks for the next page (cursor=...): where the page left each
	// member, a member that did not answer where it was. Absent when no
	// member holds more and every member answered.
	Cursor string `json:"cursor,omitempty"`
	dto.Coverage
}

// LogsWindow is a context window: chronological lines around one match.
type LogsWindow struct {
	Items      []LogEntry `json:"items"`
	MatchIndex int        `json:"match_index"`
	dto.Coverage
}

// LogsAnchor is the line a context window is around: the member that keeps
// it ("" on a single server), its instance or node, time and row, and how
// many lines the window takes on each side.
type LogsAnchor struct {
	Member, Instance, Node string
	TS, ID                 int64
	Before, After          int
}

// LogsBucket is one histogram time bucket keyed by severity.
type LogsBucket struct {
	StartMS int64            `json:"start_ms"`
	Counts  map[string]int64 `json:"counts"`
}

// LogsBuckets is a histogram, newest bucket first, summed over the members
// that answered.
type LogsBuckets struct {
	dto.List[LogsBucket]
	dto.Coverage
}

// logsInstancesMax bounds the "instances" query parameter. It deliberately
// mirrors logstore.MaxInstances by value rather than by import: this
// package is decoupled from logstore/tsdb via the LogsSearch/LogsHistogram
// callbacks (see api.Deps), so the API's own pre-validation (returning a
// stable product error code before ever calling into the store) has to
// carry its own copy of the cap instead of referencing the store's
// constant directly.
const logsInstancesMax = 64

// LogsFilter mirrors the query parameters of the logs endpoints.
type LogsFilter struct {
	Query    string
	Instance string
	// Instances is the parsed "instances" query parameter (comma-separated
	// UUIDs): an explicit set of instances to merge into one search/
	// histogram, mutually exclusive with Instance and capped at
	// logsInstancesMax. Empty (nil) means unset.
	Instances []string
	Node      string
	Level     string
	Source    string
	FromMS    int64
	ToMS      int64
	CursorTS  int64
	CursorID  int64
	// Cursor is a page's cursor (LogsPage.Cursor): where to go on with each
	// member. It takes precedence over CursorTS/CursorID, which start
	// every member at one line's time and row.
	Cursor    string
	Limit     int
	WithTotal bool
	// SourceSet records whether the query carried a source parameter at all:
	// absent keeps the historical default view (instance logs only), while an
	// explicit empty value means every source.
	SourceSet bool
}

func parseOptionalPositiveInt64(raw string) (int64, bool) {
	if raw == "" {
		return 0, true
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func parseOptionalNonNegInt(raw string) (int, bool) {
	if raw == "" {
		return 0, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// parseAndValidateLogsFilter reads and validates the query parameters shared
// by /logs/search and /logs/histogram. On invalid input it writes a 400
// product error and returns false so both endpoints enforce identical rules
// (numeric bounds, enum values, instance caps, and from < to).
func parseAndValidateLogsFilter(w http.ResponseWriter, q map[string][]string) (LogsFilter, bool) {
	get := func(key string) string {
		if vs, ok := q[key]; ok && len(vs) > 0 {
			return vs[0]
		}
		return ""
	}
	writeInvalidField := func(field, detail string) {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, detail, map[string]any{"field": field, "detail": detail})
	}
	fromMS, ok := parseOptionalPositiveInt64(get("from"))
	if !ok {
		writeInvalidField("from", "from must be a positive integer")
		return LogsFilter{}, false
	}
	toMS, ok := parseOptionalPositiveInt64(get("to"))
	if !ok {
		writeInvalidField("to", "to must be a positive integer")
		return LogsFilter{}, false
	}
	cursorTS, ok := parseOptionalPositiveInt64(get("cursor_ts"))
	if !ok {
		writeInvalidField("cursor_ts", "cursor_ts must be a positive integer")
		return LogsFilter{}, false
	}
	cursorID, ok := parseOptionalPositiveInt64(get("cursor_id"))
	if !ok {
		writeInvalidField("cursor_id", "cursor_id must be a positive integer")
		return LogsFilter{}, false
	}
	// The logs search ceiling: a window may hold far more lines than a viewer
	// should render at once, so positive requests above logsSearchMaxLimit are
	// clamped here (mirroring logstore.MaxLimit). Non-numeric or non-positive
	// values are rejected instead of falling back to the default. Whether the
	// match set is actually bigger than the page is the store's own call
	// (logstore.Result.Truncated, surfaced here via X-Logs-Truncated) - not
	// something this handler derives by probing with limit+1 itself.
	limit := logsSearchDefaultLimit
	if rawLimit := get("limit"); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed <= 0 {
			writeInvalidField("limit", "limit must be a positive integer")
			return LogsFilter{}, false
		}
		if parsed > logsSearchMaxLimit {
			parsed = logsSearchMaxLimit
		}
		limit = parsed
	}
	f := LogsFilter{
		Query:     get("q"),
		Instance:  get("instance"),
		Instances: parseInstancesParam(get("instances")),
		Node:      get("node"),
		Level:     get("level"),
		Source:    get("source"),
		FromMS:    fromMS,
		ToMS:      toMS,
		CursorTS:  cursorTS,
		CursorID:  cursorID,
		Cursor:    get("cursor"),
		Limit:     limit,
		WithTotal: get("with_total") == "1" || get("with_total") == "true",
	}
	_, f.SourceSet = q["source"]
	if !f.SourceSet {
		f.Source = logSourceInstance
	}
	if code := validateLogsInstances(f); code != "" {
		writeProductError(w, http.StatusBadRequest, code, "invalid instances filter", map[string]any{"count": len(f.Instances), "maximum": logsInstancesMax})
		return LogsFilter{}, false
	}
	if bad, ok := validateLogsFilter(f); !ok {
		writeProductError(w, http.StatusBadRequest, ErrorLogsFilterInvalid, "invalid log filter value", map[string]any{"value": bad})
		return LogsFilter{}, false
	}
	if f.FromMS > 0 && f.ToMS > 0 && f.FromMS >= f.ToMS {
		writeProductError(w, http.StatusBadRequest, ErrorQueryWindowInvalid, "from must be before to", nil)
		return LogsFilter{}, false
	}
	return f, true
}

// ErrLogsCursorInvalid: LogsSearch was given a cursor no page gave.
var ErrLogsCursorInvalid = errors.New("the logs cursor is not one a page gave")

// logsCursorMaxBytes bounds the cursor parameter: a cursor holds one
// position per member.
const logsCursorMaxBytes = 4096

const (
	logsSearchDefaultLimit = 200
	logsSearchMaxLimit     = 5000
	// logsContextMaxLines caps each side of a context window.
	logsContextMaxLines = 1000
)

// parseInstancesParam splits the "instances" query parameter (comma-
// separated UUIDs) into a slice, dropping surrounding whitespace, empty
// segments (a trailing comma or repeated commas must not produce a phantom
// empty-string instance) and duplicates - a client that lists the same
// instance twice must not eat into the logsInstancesMax cap for it. An
// absent or empty parameter yields nil, which LogsFilter.Instances treats
// as unset.
func parseInstancesParam(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// validateLogsFilter rejects enum values the store cannot match.
func validateLogsFilter(f LogsFilter) (string, bool) {
	if f.Level != "" && !logLevels[f.Level] {
		return f.Level, false
	}
	if f.Source != "" && !logSources[f.Source] {
		return f.Source, false
	}
	return "", true
}

// validateLogsInstances rejects the instances combos logstore.Filter cannot
// execute (see logstore.Filter.Instances' doc comment): Instance and
// Instances set together, or Instances beyond logsInstancesMax. Returns the
// product error code to report, or "" when the combo is valid.
func validateLogsInstances(f LogsFilter) string {
	if f.Instance != "" && len(f.Instances) > 0 {
		return ErrorLogsFilterInstancesConflict
	}
	if len(f.Instances) > logsInstancesMax {
		return ErrorLogsFilterInstancesTooMany
	}
	return ""
}

// logsSearch serves keyword search and the recent-tail default over the
// partitioned logstore.
// GET /api/v1/logs/search?q=..&instance=..&node=..&level=warn&source=instance
//
//	&from=..&to=..&cursor_ts=..&cursor_id=..&limit=..&with_total=1
func (a *apiHandlers) logsSearch(w http.ResponseWriter, r *http.Request) {
	if !validateTextField(w, "q", r.URL.Query().Get("q"), 4096) {
		return
	}
	if a.d.LogsSearch == nil {
		writeJSON(w, http.StatusOK, LogsPage{Items: []LogEntry{}})
		return
	}
	f, ok := parseAndValidateLogsFilter(w, r.URL.Query())
	if !ok {
		return
	}
	// Truncation is the store's own call now (logstore.Result.Truncated):
	// it probes one row past the effective limit internally, which is the
	// only way to get this right at the MaxLimit boundary - a limit+1 probe
	// done here, on top of the store's own clamp, could get silently
	// clamped right back down and lose the signal.
	if len(f.Cursor) > logsCursorMaxBytes {
		writeProductError(w, http.StatusBadRequest, ErrorLogsCursorInvalid, "the cursor is not one a page gave", nil)
		return
	}
	page, err := a.d.LogsSearch(r.Context(), f)
	if errors.Is(err, ErrLogsCursorInvalid) {
		writeProductError(w, http.StatusBadRequest, ErrorLogsCursorInvalid, "the cursor is not one a page gave", nil)
		return
	}
	if err != nil {
		a.writeLogQueryError(w, err)
		return
	}
	if page.Items == nil {
		page.Items = []LogEntry{}
	}
	if page.Truncated {
		w.Header().Set("X-Logs-Truncated", "1")
	}
	writeJSON(w, http.StatusOK, page)
}

// logsContext serves a grep-style window of lines around one match, within
// the match's own instance. before/after are capped at logsContextMaxLines each.
// GET /api/v1/logs/context?instance=..&ts=..&id=..&before=5&after=5
func (a *apiHandlers) logsContext(w http.ResponseWriter, r *http.Request) {
	if a.d.LogsContext == nil {
		writeJSON(w, http.StatusOK, LogsWindow{Items: []LogEntry{}})
		return
	}
	q := r.URL.Query()
	member := q.Get("member")
	instance := q.Get("instance")
	node := q.Get("node")
	ts, tsErr := strconv.ParseInt(q.Get("ts"), 10, 64)
	id, idErr := strconv.ParseInt(q.Get("id"), 10, 64)
	before, beforeOK := parseOptionalNonNegInt(q.Get("before"))
	after, afterOK := parseOptionalNonNegInt(q.Get("after"))
	// Infrastructure rows (agent/server sources) carry no instance UUID: the
	// window is then scoped to the node instead. Each side is one indexed
	// range scan with a LIMIT, run only on an explicit click, so the cap is
	// about response size, not query cost.
	if (instance == "" && node == "") || tsErr != nil || idErr != nil || ts <= 0 || id <= 0 || !beforeOK || !afterOK || before > logsContextMaxLines || after > logsContextMaxLines {
		writeProductError(w, http.StatusBadRequest, ErrorLogsContextInvalid, "context needs a row reference (instance or node), ts, id and a 0-1000 before/after window", nil)
		return
	}
	window, err := a.d.LogsContext(r.Context(), LogsAnchor{Member: member, Instance: instance, Node: node, TS: ts, ID: id, Before: before, After: after})
	if err != nil {
		a.writeLogQueryError(w, err)
		return
	}
	if window.Items == nil {
		window.Items = []LogEntry{}
	}
	writeJSON(w, http.StatusOK, window)
}

// logsHistogram counts lines per time bucket and severity for the same
// filters as search. Bucket size is in ms and clamped to 1s..24h.
// GET /api/v1/logs/histogram?q=..&level=..&from=..&to=..&bucket=60000
func (a *apiHandlers) logsHistogram(w http.ResponseWriter, r *http.Request) {
	if !validateTextField(w, "q", r.URL.Query().Get("q"), 4096) {
		return
	}
	if a.d.LogsHistogram == nil {
		writeJSON(w, http.StatusOK, LogsBuckets{List: dto.NewList[LogsBucket](nil)})
		return
	}
	f, ok := parseAndValidateLogsFilter(w, r.URL.Query())
	if !ok {
		return
	}
	bucket := int64(60_000)
	if rawBucket := r.URL.Query().Get("bucket"); rawBucket != "" {
		parsed, ok := parseOptionalPositiveInt64(rawBucket)
		if !ok {
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "bucket must be a positive integer", map[string]any{"field": "bucket", "detail": "bucket must be a positive integer"})
			return
		}
		if parsed >= 1000 && parsed <= 24*60*60*1000 {
			bucket = parsed
		}
	}
	buckets, err := a.d.LogsHistogram(r.Context(), f, bucket)
	if err != nil {
		a.writeLogQueryError(w, err)
		return
	}
	buckets.List = dto.NewList(buckets.Items)
	writeJSON(w, http.StatusOK, buckets)
}

// Backend details belong in server logs, never in a log-query response.
func (a *apiHandlers) writeLogQueryError(w http.ResponseWriter, err error) {
	if a.d.Log != nil {
		a.d.Log.Error("log query failed", "error", err)
	}
	writeProductError(w, http.StatusInternalServerError, messages.ErrorInternal, "log query failed", nil)
}
