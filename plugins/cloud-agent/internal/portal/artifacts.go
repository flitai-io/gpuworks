package portal

import (
	"context"
	"errors"
	"gpuworks.ai/cloud-agent/internal/artifact"
	"gpuworks.ai/cloud-agent/internal/store"
	"mime"
	"net/http"
	"os"
	"strconv"
	"time"
)

func (s *Server) archiveTask(ctx context.Context, ws store.Workspace, sandbox, task string) error {
	if s.Archives == nil {
		return errors.New("artifact archive is not configured")
	}
	if e := s.Store.SetArchive(ctx, task, "saving", ""); e != nil {
		return e
	}
	_, e := s.Archives.Capture(ctx, scope(ws), task, sandbox, s.Life.Runtime)
	if e != nil {
		_ = s.Store.SetArchive(context.WithoutCancel(ctx), task, "failed", e.Error())
		return e
	}
	return s.Store.SetArchive(ctx, task, "complete", "")
}
func (s *Server) artifacts(w http.ResponseWriter, r *http.Request, u store.User) {
	ws, ok := s.owned(w, r, u)
	if !ok {
		return
	}
	if s.Archives == nil {
		fail(w, 503, errors.New("artifact archive is not configured"))
		return
	}
	tasks, e := s.Store.Tasks(r.Context(), ws.ID)
	if e != nil {
		fail(w, 500, e)
		return
	}
	out := []artifact.Manifest{}
	for _, task := range tasks {
		if task.ArchiveState != "complete" {
			continue
		}
		manifest, e := s.Archives.Manifest(ws.UserID, ws.ID, task.ID)
		if e != nil {
			fail(w, 500, errors.New("committed artifact manifest is unavailable"))
			return
		}
		out = append(out, manifest)
		if len(out) >= 10 {
			break
		}
	}
	jsonOut(w, 200, out)
}
func (s *Server) archivedFile(w http.ResponseWriter, r *http.Request, u store.User) {
	ws, ok := s.owned(w, r, u)
	if !ok {
		return
	}
	if s.Archives == nil {
		fail(w, 503, errors.New("artifact archive is not configured"))
		return
	}
	file, entry, e := s.Archives.Open(ws.UserID, ws.ID, r.PathValue("task"), r.PathValue("file"))
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			fail(w, 404, errors.New("archived artifact not found"))
		} else {
			fail(w, 500, errors.New("archived artifact integrity check failed"))
		}
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": entry.Name}))
	w.Header().Set("Content-Length", strconv.FormatInt(entry.Size, 10))
	w.Header().Set("X-Content-SHA256", entry.SHA256)
	http.ServeContent(w, r, entry.Name, time.Time{}, file)
}
