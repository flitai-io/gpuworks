package portal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/store"
)

func validRunKey(key string) bool {
	if len(key) == 0 || len(key) > 128 {
		return false
	}
	for _, c := range []byte(key) {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

// Submission only commits durable intent. The injected runner owns execution,
// including wake latency; a disconnected HTTP client cannot undo an accepted run.
func (s *Server) submitRun(w http.ResponseWriter, r *http.Request, user store.User) {
	if len(r.Header.Values("Idempotency-Key")) != 1 || !validRunKey(r.Header.Get("Idempotency-Key")) {
		fail(w, 400, errors.New("Idempotency-Key must contain 1 to 128 visible ASCII bytes"))
		return
	}
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(10 * time.Second))
	defer controller.SetReadDeadline(time.Time{})
	var input struct {
		Message       string   `json:"message"`
		AttachmentIDs []string `json:"attachment_ids"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		fail(w, 400, errors.New("invalid run request"))
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		fail(w, 400, errors.New("one JSON request required"))
		return
	}
	if strings.TrimSpace(input.Message) == "" && len(input.AttachmentIDs) > 0 {
		input.Message = "请分析本次附加的文件并给出结果。"
	}
	if len(input.AttachmentIDs) > store.MaxTaskAttachments || len(input.Message) > store.MaxRunInputBytes {
		fail(w, 400, errors.New("message or attachment count exceeds the task limit"))
		return
	}
	seen := map[string]bool{}
	for _, id := range input.AttachmentIDs {
		if !store.AttachmentIDPattern.MatchString(id) || seen[id] {
			fail(w, 400, errors.New("invalid or duplicate attachment ID"))
			return
		}
		seen[id] = true
	}
	if len(input.AttachmentIDs) > 0 && s.Uploads == nil {
		fail(w, 503, errors.New("attachment storage unavailable"))
		return
	}
	if strings.TrimSpace(input.Message) == "" {
		fail(w, 400, errors.New("message required"))
		return
	}
	current, err := s.Auth.User(r)
	if err != nil || current.ID != user.ID {
		fail(w, 401, errors.New("sign in required"))
		return
	}
	workspace, ok := s.owned(w, r, current)
	if !ok {
		return
	}
	if s.Runner == nil {
		fail(w, 503, errors.New("task runner unavailable"))
		return
	}
	if s.Life != nil && s.Life.IsDraining() {
		fail(w, 503, errors.New("plugin is draining"))
		return
	}
	task, created, err := s.Store.SubmitRunWithAttachments(r.Context(), store.Task{ID: auth.ID(), WorkspaceID: workspace.ID, State: "queued", CreatedAt: time.Now().Unix()}, r.Header.Get("Idempotency-Key"), input.Message, input.AttachmentIDs)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, store.ErrAttachmentConflict) {
			fail(w, 409, errors.New("one or more attachments are unavailable in this workspace"))
		} else if errors.Is(err, store.ErrRunKeyConflict) || errors.Is(err, store.ErrTaskActive) {
			fail(w, 409, err)
		} else {
			fail(w, 500, errors.New("could not persist task"))
		}
		return
	}
	jsonOut(w, http.StatusAccepted, struct {
		Task    store.Task `json:"task"`
		Created bool       `json:"created"`
	}{task, created})
	_ = controller.Flush()
	s.Runner.Notify()
}
