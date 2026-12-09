package openclaw

import (
	"regexp"
	"strings"
)

type ResponseError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
type ResponseEvent struct {
	Type     string `json:"type"`
	Delta    string `json:"delta"`
	Response struct {
		ID     string         `json:"id"`
		Status string         `json:"status"`
		Error  *ResponseError `json:"error"`
	} `json:"response"`
	Error *ResponseError `json:"error"`
}

var bearerSecret = regexp.MustCompile(`(?i)bearer\s+[^\s"'<>]+`)
var assignedSecret = regexp.MustCompile(`(?i)(api[_-]?key|token|password|authorization)["']?\s*[:=]\s*["']?[^\s,"'<>]+`)
var longSecret = regexp.MustCompile(`[A-Za-z0-9_-]{32,}|sk-[A-Za-z0-9_-]+`)

// ErrorSummary exposes only bounded error fields, never a whole upstream body.
func ErrorSummary(problem *ResponseError, fallback string) string {
	if problem == nil {
		return fallback
	}
	text := strings.TrimSpace(problem.Code + ": " + problem.Message)
	text = bearerSecret.ReplaceAllString(text, "Bearer [redacted]")
	text = assignedSecret.ReplaceAllString(text, "credential=[redacted]")
	text = longSecret.ReplaceAllString(text, "[redacted]")
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 512 {
		text = text[:512] + "…"
	}
	if text == ":" || text == "" {
		return fallback
	}
	return text
}

// The pinned Gateway can emit response.completed with response.status=failed.
// Only a verified nested status proves success; event names alone do not.
func Terminal(event ResponseEvent) (state, reason string, terminal bool) {
	problem := event.Response.Error
	if problem == nil {
		problem = event.Error
	}
	if event.Type == "response.failed" {
		return "failed", ErrorSummary(problem, "Agent task failed"), true
	}
	if event.Type == "response.cancelled" {
		return "cancelled", "Agent task was cancelled", true
	}
	if event.Type != "response.completed" {
		return "", "", false
	}
	switch event.Response.Status {
	case "completed":
		return "completed", "", true
	case "failed":
		return "failed", ErrorSummary(problem, "Agent task failed"), true
	case "cancelled":
		return "cancelled", "Agent task was cancelled", true
	case "incomplete":
		return "failed", ErrorSummary(problem, "Agent response was incomplete"), true
	default:
		return "unknown", "Gateway ended without a verified response status; runtime retained", true
	}
}
