package portal

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"gpuworks.ai/cloud-agent/internal/attachments"
	"gpuworks.ai/cloud-agent/internal/store"
)

type attachmentLimits struct {
	MaxFileBytes       int64 `json:"max_file_bytes"`
	MaxTaskAttachments int   `json:"max_task_attachments"`
	MaxWorkspaceBytes  int64 `json:"max_workspace_bytes"`
	MaxWorkspaceFiles  int   `json:"max_workspace_files"`
	MaxTotalBytes      int64 `json:"max_total_bytes"`
}

func attachmentCapabilities() attachmentLimits {
	return attachmentLimits{store.MaxAttachmentBytes, store.MaxTaskAttachments, store.MaxWorkspaceAttachmentBytes, store.MaxWorkspaceAttachments, store.MaxTotalAttachmentBytes}
}
func (s *Server) attachmentWorkspace(w http.ResponseWriter, r *http.Request, u store.User) (store.Workspace, bool) {
	current, err := s.Auth.User(r)
	if err != nil || current.ID != u.ID {
		fail(w, 401, errors.New("session was revoked"))
		return store.Workspace{}, false
	}
	ws, ok := s.owned(w, r, current)
	if !ok {
		return ws, false
	}
	if s.Uploads == nil {
		fail(w, 503, errors.New("attachment storage unavailable"))
		return ws, false
	}
	return ws, true
}
func (s *Server) uploadAttachment(w http.ResponseWriter, r *http.Request, u store.User) {
	ws, ok := s.attachmentWorkspace(w, r, u)
	if !ok {
		return
	}
	names := r.URL.Query()["name"]
	if len(names) != 1 || !store.ValidAttachmentName(names[0]) {
		fail(w, 400, errors.New("one valid attachment filename required"))
		return
	}
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(2 * time.Minute))
	defer controller.SetReadDeadline(time.Time{})
	if s.Shutdown != nil {
		stop := context.AfterFunc(s.Shutdown, func() { _ = controller.SetReadDeadline(time.Now()) })
		defer stop()
	}
	r.Body = http.MaxBytesReader(w, r.Body, store.MaxAttachmentBytes)
	a, err := s.Uploads.Receive(r.Context(), u.ID, ws.ID, names[0], r.Body, r.ContentLength)
	if err != nil {
		var tooLarge *http.MaxBytesError
		switch {
		case errors.Is(err, attachments.ErrTooLarge) || errors.As(err, &tooLarge):
			fail(w, 413, errors.New("attachment exceeds declared length or 32 MiB limit"))
		case errors.Is(err, store.ErrAttachmentQuota):
			fail(w, 409, err)
		default:
			fail(w, 500, errors.New("could not persist attachment; retry upload"))
		}
		return
	}
	if current, err := s.Auth.User(r); err != nil || current.ID != u.ID {
		_ = s.Uploads.Delete(r.Context(), u.ID, ws.ID, a.ID)
		fail(w, 401, errors.New("session was revoked"))
		return
	}
	jsonOut(w, 201, a)
}
func (s *Server) listAttachments(w http.ResponseWriter, r *http.Request, u store.User) {
	ws, ok := s.attachmentWorkspace(w, r, u)
	if !ok {
		return
	}
	items, used, err := s.Store.Attachments(r.Context(), u.ID, ws.ID)
	if err != nil {
		fail(w, 500, errors.New("could not list attachments"))
		return
	}
	jsonOut(w, 200, struct {
		Items              []store.Attachment `json:"items"`
		Limits             attachmentLimits   `json:"limits"`
		UsedWorkspaceBytes int64              `json:"used_workspace_bytes"`
	}{items, attachmentCapabilities(), used})
}
func (s *Server) downloadAttachment(w http.ResponseWriter, r *http.Request, u store.User) {
	ws, ok := s.attachmentWorkspace(w, r, u)
	if !ok {
		return
	}
	a, file, err := s.Uploads.Open(r.Context(), u.ID, ws.ID, r.PathValue("attachmentID"))
	if err != nil {
		attachmentFailure(w, err)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.FormatInt(a.Size, 10))
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(a.Name))
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(2 * time.Minute))
	if s.Shutdown != nil {
		stop := context.AfterFunc(s.Shutdown, func() { _ = controller.SetWriteDeadline(time.Now()) })
		defer stop()
	}
	_, _ = io.Copy(w, file)
}
func (s *Server) deleteAttachment(w http.ResponseWriter, r *http.Request, u store.User) {
	ws, ok := s.attachmentWorkspace(w, r, u)
	if !ok {
		return
	}
	if err := s.Uploads.Delete(r.Context(), u.ID, ws.ID, r.PathValue("attachmentID")); err != nil {
		attachmentFailure(w, err)
		return
	}
	w.WriteHeader(204)
}
func attachmentFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		fail(w, 404, errors.New("attachment not found"))
	case errors.Is(err, store.ErrAttachmentConflict):
		fail(w, 409, err)
	default:
		fail(w, 500, errors.New("attachment storage operation failed"))
	}
}
