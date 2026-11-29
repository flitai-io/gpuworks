package portal

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/cloud-agent/internal/store"
)

const maxEventPageBytes = 1 << 20

var errEventSession = errors.New("session expired")

type eventCursor struct {
	Owner     string `json:"owner"`
	Workspace string `json:"workspace"`
	Sequence  string `json:"sequence"`
}
type eventDTO struct {
	ID        string          `json:"id"`
	TaskID    string          `json:"task_id"`
	Type      string          `json:"type"`
	Data      json.RawMessage `json:"data"`
	CreatedAt int64           `json:"created_at"`
}
type eventPage struct {
	Events  []eventDTO `json:"events"`
	Cursor  string     `json:"cursor"`
	HasMore bool       `json:"has_more"`
}

func (s *Server) encodeCursor(user, workspace string, seq int64) string {
	data, _ := json.Marshal(eventCursor{user, workspace, strconv.FormatInt(seq, 10)})
	mac := hmac.New(sha256.New, s.EventKey)
	mac.Write(data)
	return base64.RawURLEncoding.EncodeToString(data) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func (s *Server) decodeCursor(raw, user, workspace string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	if len(raw) > 1024 {
		return 0, errors.New("invalid event cursor")
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 2 {
		return 0, errors.New("invalid event cursor")
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return 0, errors.New("invalid event cursor")
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0, errors.New("invalid event cursor")
	}
	mac := hmac.New(sha256.New, s.EventKey)
	mac.Write(data)
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return 0, errors.New("invalid event cursor")
	}
	var cursor eventCursor
	if json.Unmarshal(data, &cursor) != nil || cursor.Owner != user || cursor.Workspace != workspace {
		return 0, errors.New("event cursor belongs to a different scope")
	}
	seq, err := strconv.ParseInt(cursor.Sequence, 10, 64)
	if err != nil || seq < 0 || strconv.FormatInt(seq, 10) != cursor.Sequence {
		return 0, errors.New("invalid event cursor")
	}
	return seq, nil
}
func eventPosition(r *http.Request) (string, int, error) {
	query := r.URL.Query()
	if len(query["after"]) > 1 || len(query["limit"]) > 1 || len(r.Header.Values("Last-Event-ID")) > 1 {
		return "", 0, errors.New("ambiguous event cursor")
	}
	raw := query.Get("after")
	header := r.Header.Get("Last-Event-ID")
	if raw != "" && header != "" && raw != header {
		return "", 0, errors.New("conflicting event cursors")
	}
	if raw == "" {
		raw = header
	}
	limit := 100
	if value := query.Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > 200 {
			return "", 0, errors.New("event limit must be 1 to 200")
		}
		limit = parsed
	}
	return raw, limit, nil
}
func (s *Server) eventAccess(w http.ResponseWriter, r *http.Request, user store.User) (store.Workspace, int64, int, bool) {
	workspace, ok := s.owned(w, r, user)
	if !ok {
		return workspace, 0, 0, false
	}
	if len(s.EventKey) < 16 {
		fail(w, 503, errors.New("event cursor key unavailable"))
		return workspace, 0, 0, false
	}
	raw, limit, err := eventPosition(r)
	if err != nil {
		fail(w, 400, err)
		return workspace, 0, 0, false
	}
	seq, err := s.decodeCursor(raw, user.ID, workspace.ID)
	if err != nil {
		fail(w, 400, err)
		return workspace, 0, 0, false
	}
	head, err := s.Store.CurrentEventSequence(r.Context(), workspace.ID)
	if err != nil {
		fail(w, 500, errors.New("could not validate event cursor"))
		return workspace, 0, 0, false
	}
	if seq > head {
		fail(w, 400, errors.New("event cursor is beyond this workspace history"))
		return workspace, 0, 0, false
	}
	return workspace, seq, limit, true
}
func (s *Server) eventBatch(r *http.Request, user store.User, workspace string, after int64, limit int) (eventPage, int64, error) {
	current, err := s.Auth.User(r)
	if err != nil || current.ID != user.ID {
		return eventPage{}, after, errEventSession
	}
	events, err := s.Store.Events(r.Context(), workspace, after, limit)
	if err != nil {
		return eventPage{}, after, err
	}
	page := eventPage{Events: []eventDTO{}, Cursor: s.encodeCursor(user.ID, workspace, after), HasMore: len(events) >= limit}
	size := 0
	for _, event := range events {
		item := eventDTO{s.encodeCursor(user.ID, workspace, event.Seq), event.TaskID, event.Type, event.Data, event.CreatedAt}
		encoded, err := json.Marshal(item)
		if err != nil {
			return eventPage{}, after, err
		}
		if size+len(encoded)+1 > maxEventPageBytes-4096 {
			page.HasMore = true
			break
		}
		size += len(encoded) + 1
		page.Events = append(page.Events, item)
		page.Cursor = item.ID
		after = event.Seq
	}
	more, err := s.Store.HasRunEventsAfter(r.Context(), workspace, after)
	if err != nil {
		return eventPage{}, after, err
	}
	page.HasMore = more
	return page, after, nil
}
func (s *Server) events(w http.ResponseWriter, r *http.Request, user store.User) {
	workspace, after, limit, ok := s.eventAccess(w, r, user)
	if !ok {
		return
	}
	page, _, err := s.eventBatch(r, user, workspace.ID, after, limit)
	if err != nil {
		eventFailure(w, err)
		return
	}
	jsonOut(w, 200, page)
}

// Streams are finite subscriptions to persisted facts. Every batch rechecks the
// session, and database cursors are closed before waiting or writing to clients.
func (s *Server) eventStream(w http.ResponseWriter, r *http.Request, user store.User) {
	absoluteEnd := time.Now().Add(90 * time.Second)
	ctx, cancel := context.WithDeadline(r.Context(), absoluteEnd)
	defer cancel()
	r = r.WithContext(ctx)
	workspace, after, limit, ok := s.eventAccess(w, r, user)
	if !ok {
		return
	}
	page, next, err := s.eventBatch(r, user, workspace.ID, after, limit)
	if err != nil {
		eventFailure(w, err)
		return
	}
	controller := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	total, count := 0, 0
	write := func(text string) bool {
		now := time.Now()
		if !now.Before(absoluteEnd) {
			return false
		}
		if total+len(text) > maxEventPageBytes {
			return false
		}
		deadline := now.Add(10 * time.Second)
		if deadline.After(absoluteEnd) {
			deadline = absoluteEnd
		}
		_ = controller.SetWriteDeadline(deadline)
		_, err := fmt.Fprint(w, text)
		if err != nil {
			return false
		}
		total += len(text)
		return controller.Flush() == nil
	}
	if !write("retry: 1000\n\n") {
		return
	}
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	heartbeat := time.NewTicker(10 * time.Second)
	defer heartbeat.Stop()
	lifetime := time.NewTimer(time.Until(absoluteEnd))
	defer lifetime.Stop()
	defer controller.SetWriteDeadline(time.Time{})
	for {
		for _, event := range page.Events {
			data, _ := json.Marshal(event)
			if !write("id: " + event.ID + "\nevent: run\ndata: " + string(data) + "\n\n") {
				return
			}
			count++
			if count >= 200 {
				return
			}
		}
		page.Events = nil
		after = next
		if page.HasMore {
			page, next, err = s.eventBatch(r, user, workspace.ID, after, limit)
		} else {
			select {
			case <-r.Context().Done():
				return
			case <-lifetime.C:
				return
			case <-heartbeat.C:
				if !write(": heartbeat\n\n") {
					return
				}
				continue
			case <-poll.C:
			}
			page, next, err = s.eventBatch(r, user, workspace.ID, after, limit)
		}
		if err != nil {
			kind := "server_error"
			if errors.Is(err, errEventSession) {
				kind = "auth_required"
			}
			write("event: " + kind + "\ndata: {\"error\":\"event subscription ended\"}\n\n")
			return
		}
	}
}

func eventFailure(w http.ResponseWriter, err error) {
	if errors.Is(err, errEventSession) {
		fail(w, 401, errors.New("sign in required"))
	} else {
		fail(w, 500, errors.New("could not read persisted events"))
	}
}
