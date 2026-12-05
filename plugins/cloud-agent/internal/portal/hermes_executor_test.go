package portal

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"gpuworks.ai/cloud-agent/internal/hermes"
)

func TestHermesRunUsesNativeIdentityAndFinalOutput(t *testing.T) {
	for _, tc := range []struct{ name, terminal, want string }{
		{"completed", `{"event":"run.completed","run_id":"run-one","seq":2,"completed":true,"output":"native final"}`, "completed"},
		{"mismatched-run", `{"event":"run.completed","run_id":"another-run","seq":2,"completed":true,"output":"wrong"}`, "error"},
		{"partial", `{"event":"run.completed","run_id":"run-one","seq":2,"completed":true,"partial":true,"output":"partial"}`, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var starts atomic.Int32
			s, task, runtime := executorFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /v1/runs":
					starts.Add(1)
					var request struct{ Input, SessionID string }
					var body map[string]json.RawMessage
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					_ = json.Unmarshal(body["input"], &request.Input)
					_ = json.Unmarshal(body["session_id"], &request.SessionID)
					if request.Input != "durable-input" || request.SessionID != "workspace" || r.Header.Get("Idempotency-Key") != "task" {
						t.Error("native dispatch lost durable scope")
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(202)
					io.WriteString(w, `{"run_id":"run-one","status":"started","session_id":"workspace"}`)
				case "GET /v1/runs/run-one/events":
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, gatewayWire(`{"event":"message.delta","run_id":"run-one","seq":1,"delta":"interim"}`, tc.terminal))
				default:
					t.Error("unexpected Hermes route", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			}), false)
			runtime.agentKind = "hermes"
			s.Hermes = &hermes.Client{HTTP: s.Gateway.HTTP}
			if _, err := s.Store.DB.Exec(`UPDATE workspaces SET agent_kind='hermes' WHERE id='workspace'`); err != nil {
				t.Fatal(err)
			}
			p := executorPrepared(t, s, task)
			result, err := (&runExecutor{server: s}).Execute(context.Background(), task, p)
			if tc.want == "error" {
				if err == nil {
					t.Fatal("different run settled task")
				}
				return
			}
			if err != nil || result.State != tc.want {
				t.Fatal("unexpected native outcome", result.State, err)
			}
			if tc.want == "completed" && result.Text != "native final" {
				t.Fatal("interim delta replaced native final output")
			}
			if starts.Load() != 1 {
				t.Fatal("native run was submitted twice")
			}
			events, err := s.Store.Events(context.Background(), "workspace", 0, 20)
			if err != nil {
				t.Fatal(err)
			}
			bound := false
			for _, event := range events {
				if event.Type == "agent.run.bound" {
					bound = strings.Contains(string(event.Data), `"driver":"hermes"`) && strings.Contains(string(event.Data), `"run_id":"run-one"`)
				}
			}
			if !bound {
				t.Fatal("native driver/identity not durably recorded")
			}
		})
	}
}
