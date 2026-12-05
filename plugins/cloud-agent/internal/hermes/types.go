// Package hermes implements the public Hermes Agent v0.22.6 Runs API.
// It owns HTTP protocol validation, not workspace scheduling or replay policy.
package hermes

import (
	"encoding/json"
	"errors"
	"regexp"
)

const MaxRequestBytes = 10_000_000
const Version = "0.22.6"
const SourceCommit = "f0d94882e89ab8d4098b5bb2f166adfb9ee0a0ab"

var identity = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type Run struct {
	Object      string          `json:"object,omitempty"`
	RunID       string          `json:"run_id"`
	Status      string          `json:"status"`
	SessionID   string          `json:"session_id,omitempty"`
	Output      string          `json:"output,omitempty"`
	Completed   *bool           `json:"completed,omitempty"`
	Partial     bool            `json:"partial,omitempty"`
	Interrupted bool            `json:"interrupted,omitempty"`
	Accepted    bool            `json:"accepted,omitempty"`
	Error       json.RawMessage `json:"error,omitempty"`
	Usage       json.RawMessage `json:"usage,omitempty"`
}
type RunEvent struct {
	Event       string          `json:"event"`
	RunID       string          `json:"run_id"`
	Seq         *int64          `json:"seq,omitempty"`
	Timestamp   float64         `json:"timestamp,omitempty"`
	Delta       string          `json:"delta,omitempty"`
	Text        string          `json:"text,omitempty"`
	Output      string          `json:"output,omitempty"`
	Completed   *bool           `json:"completed,omitempty"`
	Partial     bool            `json:"partial,omitempty"`
	Interrupted bool            `json:"interrupted,omitempty"`
	Error       json.RawMessage `json:"error,omitempty"`
	Usage       json.RawMessage `json:"usage,omitempty"`
}

// Terminal identifies a terminal event, including interrupted/contradictory
// evidence which must remain unknown. Callers must verify RunID via DecodeEvent.
func Terminal(e RunEvent) (state, reason string, done bool) {
	switch e.Event {
	case "run.completed":
		if e.Completed == nil || !*e.Completed || e.Partial || e.Interrupted {
			return "unknown", "Hermes completion evidence is incomplete or contradictory", true
		}
		return "completed", "", true
	case "run.failed":
		if e.Completed != nil && *e.Completed {
			return "unknown", "Hermes terminal flags contradict failed status", true
		}
		return "failed", "Hermes reported a failed run", true
	case "run.cancelled":
		if e.Completed != nil && *e.Completed {
			return "unknown", "Hermes terminal flags contradict cancellation", true
		}
		return "failed", "Hermes confirmed cancellation", true
	case "run.interrupted":
		return "unknown", "Hermes was interrupted; execution termination is not confirmed", true
	default:
		return "", "", false
	}
}

// Outcome returns only positively observed terminal evidence. A missing run,
// queued/running/stopping status or interrupted owner epoch never authorizes replay.
func (r Run) Outcome() (state, reason string, verified bool) {
	if !identity.MatchString(r.RunID) {
		return "unknown", "Hermes status has no valid native run identity", false
	}
	// The pinned canonical run_projection returns a committed normalized status
	// without the SSE's completed/partial flags. Explicit contradictions still fail.
	if r.Status == "completed" {
		if (r.Completed != nil && !*r.Completed) || r.Partial || r.Interrupted {
			return "unknown", "Hermes completion flags are contradictory", false
		}
		return "completed", "", true
	}
	e := RunEvent{Event: "run." + r.Status, RunID: r.RunID, Completed: r.Completed, Partial: r.Partial, Interrupted: r.Interrupted}
	state, reason, done := Terminal(e)
	if !done {
		return "unknown", "Hermes run has no confirmed terminal outcome", false
	}
	return state, reason, state == "completed" || state == "failed"
}
func DecodeEvent(data []byte, expectedRunID string) (RunEvent, error) {
	var e RunEvent
	if !identity.MatchString(expectedRunID) || json.Unmarshal(data, &e) != nil || e.Event == "" || e.RunID != expectedRunID || (e.Seq != nil && *e.Seq < 0) {
		return e, errors.New("invalid Hermes event or run identity mismatch")
	}
	return e, nil
}

type Capabilities struct {
	Object   string                     `json:"object"`
	Platform string                     `json:"platform"`
	Model    string                     `json:"model"`
	Features map[string]json.RawMessage `json:"features"`
}
