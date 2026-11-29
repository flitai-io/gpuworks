package portal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/store"
)

// The legacy streaming endpoint observes the same journal as /runs + /events.
// It owns no execution goroutine or runtime reference; disconnect only detaches
// this observer. New clients should submit once and reconnect by event cursor.
func (s *Server) chat(w http.ResponseWriter, r *http.Request, user store.User) {
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(10 * time.Second))
	var input struct {
		Message string `json:"message"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		fail(w, 400, errors.New("invalid chat request"))
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		fail(w, 400, errors.New("one JSON request required"))
		return
	}
	_ = controller.SetReadDeadline(time.Time{})
	if strings.TrimSpace(input.Message) == "" {
		fail(w, 400, errors.New("message required"))
		return
	}
	current, err := s.Auth.User(r)
	if err != nil || current.ID != user.ID {
		fail(w, 401, errors.New("session was revoked"))
		return
	}
	workspace, ok := s.owned(w, r, current)
	if !ok {
		return
	}
	if s.Runner == nil || s.Life.IsDraining() {
		fail(w, 503, errors.New("task runner unavailable"))
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		key = auth.ID()
	}
	if len(r.Header.Values("Idempotency-Key")) > 1 || !validRunKey(key) {
		fail(w, 400, errors.New("invalid Idempotency-Key"))
		return
	}
	task, _, err := s.Store.SubmitRun(r.Context(), store.Task{ID: auth.ID(), WorkspaceID: workspace.ID, State: "queued", CreatedAt: time.Now().Unix()}, key, input.Message)
	if err != nil {
		if errors.Is(err, store.ErrRunKeyConflict) || errors.Is(err, store.ErrTaskActive) {
			fail(w, 409, err)
		} else {
			fail(w, 500, errors.New("could not persist task"))
		}
		return
	}
	s.Runner.Notify()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Task-ID", task.ID)
	expires := time.Now().Add(30 * time.Minute)
	write := func(value any) bool {
		if !time.Now().Before(expires) {
			return false
		}
		data, err := json.Marshal(value)
		if err != nil {
			return false
		}
		deadline := time.Now().Add(10 * time.Second)
		if deadline.After(expires) {
			deadline = expires
		}
		_ = controller.SetWriteDeadline(deadline)
		if _, err = fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return false
		}
		return controller.Flush() == nil
	}
	_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err = io.WriteString(w, ": accepted\n\n"); err != nil {
		return
	}
	if controller.Flush() != nil {
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), expires)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var after int64
	var runID string
	for {
		if _, err = s.Auth.User(r); err != nil {
			return
		}
		events, err := s.Store.Events(ctx, workspace.ID, after, 200)
		if err != nil {
			return
		}
		for _, event := range events {
			after = event.Seq
			if event.TaskID != task.ID {
				continue
			}
			var data struct {
				RunID  string `json:"run_id"`
				Delta  string `json:"delta"`
				Reason string `json:"reason"`
			}
			if json.Unmarshal(event.Data, &data) != nil {
				return
			}
			switch event.Type {
			case "agent.run.bound":
				runID = data.RunID
				if !write(map[string]any{"type": "response.created", "response": map[string]string{"id": runID, "status": "in_progress"}}) {
					return
				}
			case "agent.message.delta":
				if !write(map[string]string{"type": "response.output_text.delta", "delta": data.Delta}) {
					return
				}
			case "run.completed", "run.failed", "run.unknown":
				state := strings.TrimPrefix(event.Type, "run.")
				response := map[string]any{"id": runID, "status": state}
				if data.Reason != "" {
					response["error"] = map[string]string{"message": data.Reason}
				}
				write(map[string]any{"type": "response.completed", "response": response})
				return
			}
		}
		if len(events) == 200 {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
