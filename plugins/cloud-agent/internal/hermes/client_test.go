package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunHTTPWireAndCanonicalStatusHistory(t *testing.T) {
	calls := map[string]int{}
	var callsMu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsMu.Lock()
		calls[r.Method+" "+r.URL.Path]++
		callsMu.Unlock()
		if r.Header.Get("Authorization") != "Bearer gateway-secret" || r.Header.Get("e2b-traffic-access-token") != "traffic-secret" || r.Header.Get("cube-traffic-access-token") != "traffic-secret" || r.Header.Get("Cookie") != "" || r.Header.Get("X-OpenClaw-Session-Key") != "" {
			t.Error("runtime credential boundary violated")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/runs":
			var body map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if len(body) != 2 || string(body["input"]) != `"read 中文 file"` || string(body["session_id"]) != `"workspace"` || r.Header.Get("Idempotency-Key") != "task-identity" || r.Header.Get("X-Hermes-Session-Key") != "workspace" {
				t.Error("durable native admission wire changed")
			}
			w.WriteHeader(202)
			io.WriteString(w, `{"run_id":"run_owned","status":"started"}`)
		case "GET /v1/runs/run_owned":
			// Fixed v0.22.6 canonical run_projection omits the SSE completed flag.
			io.WriteString(w, `{"run_id":"run_owned","status":"completed","session_id":"workspace","output":"authoritative final","usage":{"input_tokens":7,"output_tokens":9}}`)
		case "POST /v1/runs/run_owned/stop":
			io.WriteString(w, `{"run_id":"run_owned","status":"stopping","admission_id":"admission"}`)
		case "GET /api/sessions/workspace/messages":
			if r.URL.Query().Get("include_compacted") != "true" || r.URL.Query().Get("inline_images") != "false" || r.URL.Query().Get("limit") != "500" || r.URL.Query().Get("offset") != "0" || r.URL.Query().Get("order") != "oldest" {
				t.Error("native history options missing")
			}
			io.WriteString(w, `{"object":"list","session_id":"workspace_continuation","data":[{"id":1,"session_id":"workspace","role":"user","content":"native history"}],"pagination":{"limit":500,"offset":0,"order":"oldest","returned":1}}`)
		case "GET /v1/capabilities":
			io.WriteString(w, `{"object":"hermes.api_server.capabilities","platform":"hermes-agent","model":"hermes-agent","features":{"run_submission":true,"run_status":true,"run_stop":true,"session_continuity_header":"X-Hermes-Session-Id"}}`)
		default:
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := &Client{HTTP: server.Client()}
	ctx := context.Background()
	run, err := client.Start(ctx, server.URL, "gateway-secret", "traffic-secret", "workspace", "task-identity", "read 中文 file")
	if err != nil || run.RunID != "run_owned" || run.Status != "started" {
		t.Fatal("start receipt", run, err)
	}
	stopped, err := client.Stop(ctx, server.URL, "gateway-secret", "traffic-secret", run.RunID)
	if err != nil || stopped.Status != "stopping" {
		t.Fatal("stop request", err)
	}
	if state, _, verified := stopped.Outcome(); verified || state != "unknown" {
		t.Fatal("stop acknowledgement became terminal proof")
	}
	status, err := client.Status(ctx, server.URL, "gateway-secret", "traffic-secret", run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if state, _, verified := status.Outcome(); state != "completed" || !verified || status.Output != "authoritative final" {
		t.Fatal("canonical completion not recognized")
	}
	history, err := client.History(ctx, server.URL, "gateway-secret", "traffic-secret", "workspace")
	if err != nil || !strings.Contains(string(history), "native history") {
		t.Fatal("history", err)
	}
	caps, err := client.Capabilities(ctx, server.URL, "gateway-secret", "traffic-secret")
	if err != nil || !caps.Supports("run_status") || caps.Supports("session_continuity_header") || caps.Supports("missing") {
		t.Fatal("typed capability interpretation", err)
	}
	callsMu.Lock()
	defer callsMu.Unlock()
	if calls["POST /v1/runs"] != 1 || calls["POST /v1/runs/run_owned/stop"] != 1 || calls["GET /v1/runs/run_owned"] != 1 {
		t.Fatal("client silently repeated or polled native operations")
	}
}
func TestHermesRejectsRedirectsWithoutLeakingCredentials(t *testing.T) {
	var outside atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		outside.Add(1)
		t.Error("credentials reached redirect target")
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL+"/leak", 307) }))
	defer source.Close()
	client := &Client{HTTP: source.Client()}
	_, err := client.Start(context.Background(), source.URL, "gateway-secret", "traffic-secret", "workspace", "task", "input")
	var protocol *HTTPError
	if !errors.As(err, &protocol) || protocol.StatusCode != 307 || outside.Load() != 0 {
		t.Fatal("redirect was not refused", err)
	}
	if strings.Contains(err.Error(), "gateway-secret") || strings.Contains(err.Error(), "traffic-secret") {
		t.Fatal("credential leaked in error")
	}
}
func TestHermesStatusNeverInventsTerminalEvidence(t *testing.T) {
	cases := []struct {
		name, body, state   string
		status              int
		wantError, verified bool
	}{
		{name: "missing", status: 404, body: `{"error":{"message":"gateway-secret"}}`, wantError: true},
		{name: "wrong-id", status: 200, body: `{"run_id":"run_foreign","status":"completed"}`, wantError: true},
		{name: "malformed", status: 200, body: `{`, wantError: true},
		{name: "running", status: 200, body: `{"run_id":"run_owned","status":"running"}`, state: "unknown"},
		{name: "unknown", status: 200, body: `{"run_id":"run_owned","status":"unknown"}`, state: "unknown"},
		{name: "interrupted", status: 200, body: `{"run_id":"run_owned","status":"interrupted"}`, state: "unknown"},
		{name: "incomplete", status: 200, body: `{"run_id":"run_owned","status":"incomplete"}`, state: "unknown"},
		{name: "contradiction", status: 200, body: `{"run_id":"run_owned","status":"completed","completed":false}`, state: "unknown"},
		{name: "failed", status: 200, body: `{"run_id":"run_owned","status":"failed"}`, state: "failed", verified: true},
		{name: "cancelled", status: 200, body: `{"run_id":"run_owned","status":"cancelled"}`, state: "failed", verified: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status); io.WriteString(w, tc.body) }))
			defer server.Close()
			client := &Client{HTTP: server.Client()}
			run, err := client.Status(context.Background(), server.URL, "gateway-secret", "traffic-secret", "run_owned")
			if (err != nil) != tc.wantError {
				t.Fatal("unexpected status error", err)
			}
			if err != nil {
				if tc.status == 404 && !errors.Is(err, ErrNotFound) {
					t.Fatal("404 missing unknown marker", err)
				}
				if strings.Contains(err.Error(), "gateway-secret") {
					t.Fatal("raw upstream error leaked")
				}
				return
			}
			state, _, verified := run.Outcome()
			if state != tc.state || verified != tc.verified {
				t.Fatal("status evidence misclassified", state, verified)
			}
		})
	}
}
func TestRunEventsRemainStreamingAndCancellationPropagates(t *testing.T) {
	sent := make(chan struct{})
	cancelled := make(chan struct{})
	const first = "data: {\"event\":\"message.delta\",\"run_id\":\"run_owned\",\"seq\":0,\"delta\":\"live\"}\n\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/runs/run_owned/events" {
			t.Error("events route changed")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, first)
		w.(http.Flusher).Flush()
		close(sent)
		<-r.Context().Done()
		close(cancelled)
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := &Client{HTTP: server.Client()}
	response, err := client.Events(ctx, server.URL, "token", "traffic", "run_owned")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	<-sent
	data := make([]byte, len(first))
	if _, err = io.ReadFull(response.Body, data); err != nil || string(data) != first {
		t.Fatal("events buffered or altered", err)
	}
	cancel()
	response.Body.Close()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("observer cancellation did not close Hermes stream")
	}
}
func TestRunEventWireMatchesPinnedSchema(t *testing.T) {
	event, err := DecodeEvent([]byte(`{"event":"message.delta","run_id":"run_owned","timestamp":42.5,"seq":3,"delta":"visible"}`), "run_owned")
	if err != nil || event.Event != "message.delta" || event.Delta != "visible" || event.Seq == nil || *event.Seq != 3 {
		t.Fatal("delta contract", err)
	}
	cases := []struct {
		data, state string
		done        bool
	}{
		{`{"event":"run.completed","run_id":"run_owned","completed":true,"partial":false,"interrupted":false,"output":"final"}`, "completed", true},
		{`{"event":"run.completed","run_id":"run_owned"}`, "unknown", true},
		{`{"event":"run.completed","run_id":"run_owned","completed":true,"partial":true}`, "unknown", true},
		{`{"event":"run.failed","run_id":"run_owned","error":"safe failure"}`, "failed", true},
		{`{"event":"run.cancelled","run_id":"run_owned"}`, "failed", true},
		{`{"event":"run.interrupted","run_id":"run_owned"}`, "unknown", true},
		{`{"event":"run.started","run_id":"run_owned"}`, "", false},
	}
	for _, tc := range cases {
		e, err := DecodeEvent([]byte(tc.data), "run_owned")
		if err != nil {
			t.Fatal(err)
		}
		state, _, done := Terminal(e)
		if state != tc.state || done != tc.done {
			t.Fatal("event terminal proof", state, done)
		}
	}
	if _, err = DecodeEvent([]byte(`{"event":"run.completed","run_id":"run_foreign","completed":true}`), "run_owned"); err == nil {
		t.Fatal("foreign event accepted")
	}
}

func TestHermesBoundedJSONAndInvalidGatewayFailClosed(t *testing.T) {
	for _, mode := range []string{"oversized-history", "malformed-history", "false-sse"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "oversized-history" {
					w.Header().Set("Content-Length", "8388609")
					w.WriteHeader(200)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, "null")
			}))
			defer server.Close()
			client := &Client{HTTP: server.Client()}
			if mode == "false-sse" {
				response, err := client.Events(context.Background(), server.URL, "token", "traffic", "run_owned")
				if err == nil {
					response.Body.Close()
					t.Fatal("non-SSE stream accepted")
				}
			} else {
				_, err := client.History(context.Background(), server.URL, "token", "traffic", "workspace")
				if err == nil {
					t.Fatal("invalid history accepted")
				}
				if mode == "oversized-history" && !errors.Is(err, ErrResponseLimit) {
					t.Fatal("history byte limit not enforced", err)
				}
			}
		})
	}
	client := &Client{}
	for _, address := range []string{"file:///etc/passwd", "http://user:password@host", "http://host/base?token=secret", "http://host/base#fragment", "http://host/base/../escape"} {
		if _, err := client.Start(context.Background(), address, "token", "traffic", "workspace", "task", "input"); err == nil {
			t.Fatal("invalid runtime address accepted")
		}
	}
}
func TestHermesKeyedPOSTIsNotTransparentlyReplayed(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			io.WriteString(w, `{"object":"hermes.api_server.capabilities","platform":"hermes-agent","features":{}}`)
			return
		}
		posts.Add(1)
		io.Copy(io.Discard, r.Body)
		connection, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		connection.Close()
	}))
	defer server.Close()
	client := &Client{HTTP: server.Client()}
	// Prime an idle connection, because Transport normally considers retrying
	// keyed requests when a reused connection dies while reading its response.
	if _, err := client.Capabilities(context.Background(), server.URL, "token", "traffic"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Start(context.Background(), server.URL, "token", "traffic", "workspace", "task", "input"); err == nil {
		t.Fatal("lost response became accepted success")
	}
	if posts.Load() != 1 {
		t.Fatal("uncertain keyed dispatch was repeated", posts.Load())
	}
}
