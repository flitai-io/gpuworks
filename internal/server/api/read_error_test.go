package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/rpccontext"
)

// A handler of an extension's route that says it only reads answers a refusal
// as the retryable 503 it is. WriteError, and a request that sent a write, do
// not: nothing proves there that the request may be sent again.
func TestAReadOfAnExtensionKeepsItsRefusal(t *testing.T) {
	unavailable := messages.AuditUnavailable(errors.New("dial db.internal refused"))
	for _, c := range []struct {
		name   string
		handle http.HandlerFunc
		status int
		code   string
		retry  string
	}{
		{"a read", func(w http.ResponseWriter, _ *http.Request) {
			WriteReadError(w, http.StatusInternalServerError, unavailable)
		},
			http.StatusServiceUnavailable, messages.ErrorServiceUnavailable, "5"},
		{"any other error of a read", func(w http.ResponseWriter, _ *http.Request) {
			WriteReadError(w, http.StatusConflict, messages.AuditNotEnabled())
		}, http.StatusConflict, messages.ErrorAuditNotEnabled, ""},
		{"a handler that does not say so", func(w http.ResponseWriter, _ *http.Request) {
			WriteError(w, http.StatusServiceUnavailable, unavailable)
		}, http.StatusInternalServerError, messages.ErrorClusterWriteOutcomeUnknown, ""},
		{"a handler that sent a write all the same", func(w http.ResponseWriter, r *http.Request) {
			rpccontext.Mark(r.Context(), rpccontext.CommitSend)
			WriteReadError(w, http.StatusServiceUnavailable, unavailable)
		}, http.StatusInternalServerError, messages.ErrorClusterWriteOutcomeUnknown, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			answerScope(openLedger(http.MethodGet, "/api/v1/x/acme/events", c.handle)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
			var body struct {
				Code  string `json:"code"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if rec.Code != c.status || body.Code != c.code || rec.Header().Get("Retry-After") != c.retry {
				t.Errorf("answered %d %s, Retry-After %q; want %d %s, %q", rec.Code, rec.Body, rec.Header().Get("Retry-After"), c.status, c.code, c.retry)
			}
		})
	}
}
