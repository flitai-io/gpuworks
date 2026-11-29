package portal

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gpuworks.ai/cloud-agent/internal/hermes"
)

func TestHermesRecoveryOnlySettlesExactCommittedRun(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		code       int
		complete   bool
	}{
		{"completed", `{"object":"hermes.run","run_id":"run-one","status":"completed","output":"native recovered answer"}`, 200, true},
		{"stopping", `{"run_id":"run-one","status":"stopping"}`, 200, false},
		{"missing", `{"error":"not found"}`, 404, false},
		{"wrong-run", `{"run_id":"another-run","status":"completed","output":"wrong answer"}`, 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var observations atomic.Int32
			s, task, runtime := executorFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/v1/runs/run-one" {
					t.Error("recovery replayed or changed run")
					w.WriteHeader(400)
					return
				}
				observations.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.body)
			}), false)
			ctx := context.Background()
			runtime.agentKind = "hermes"
			s.Hermes = &hermes.Client{HTTP: s.Gateway.HTTP}
			if _, err := s.Store.DB.Exec(`UPDATE workspaces SET agent_kind='hermes' WHERE id='workspace'`); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Store.ClaimRun(ctx, task.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.Store.RecordGatewayRun(ctx, task.ID, "run-one"); err != nil {
				t.Fatal(err)
			}
			ws, err := s.Store.WorkspaceByID(ctx, "workspace")
			if err != nil {
				t.Fatal(err)
			}
			_ = s.ReconcileWorkspace(ctx, ws)
			active, err := s.Store.ActiveTasks(ctx, ws.ID)
			if err != nil || active == tc.complete {
				t.Fatal("unproven native outcome released or retained capacity", err)
			}
			messages, err := s.Store.Messages(ctx, ws.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.complete {
				if len(messages) != 2 || messages[1].Content != "native recovered answer" {
					t.Fatal("exact native final was not projected")
				}
				if err = s.ReconcileWorkspace(ctx, ws); err != nil || observations.Load() != 1 {
					t.Fatal("completed recovery repeated native operation", err)
				}
			} else if len(messages) != 1 {
				t.Fatal("recovery invented an answer")
			}
		})
	}
}

func TestHermesCancellationAcceptanceRetainsTaskOwnership(t *testing.T) {
	s, task, runtime := executorFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/runs/run-one/stop" {
			t.Error("wrong cancellation target")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(202)
		io.WriteString(w, `{"run_id":"run-one","status":"stopping","accepted":true}`)
	}), false)
	ctx := context.Background()
	runtime.agentKind = "hermes"
	s.Hermes = &hermes.Client{HTTP: s.Gateway.HTTP}
	if _, err := s.Store.DB.Exec(`UPDATE workspaces SET agent_kind='hermes' WHERE id='workspace'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.ClaimRun(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.RecordGatewayRun(ctx, task.ID, "run-one"); err != nil {
		t.Fatal(err)
	}
	ws, err := s.Store.WorkspaceByID(ctx, "workspace")
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.cancelHermes(w, httptest.NewRequest("POST", "/cancel", nil), ws)
	if w.Code != 202 || !strings.Contains(w.Body.String(), `"confirmed":false`) {
		t.Fatal("stop acceptance misreported", w.Code)
	}
	fresh, err := s.Store.TaskByID(ctx, task.ID)
	if err != nil || fresh.State != "running" {
		t.Fatal("stop acceptance freed unconfirmed task", err)
	}
}
