// Package artifact archives bounded, ordinary workspace files through the
// standard provider API. It never mounts a sandbox volume on the controller.
package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	MaxFiles     = 64
	MaxBytes     = 16 << 20
	MaxFileBytes = 8 << 20
	MaxDepth     = 4
)

var safeID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

type Source interface {
	Files(context.Context, cubesandbox.Scope, string, string) ([]cubesandbox.File, error)
	ReadFile(context.Context, cubesandbox.Scope, string, string) ([]byte, error)
}
type Entry struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	SourcePath string `json:"source_path"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
}

// Manifest is the single named shape of each opaque manifest.json file.
type Manifest struct {
	Version     int     `json:"version"`
	OwnerID     string  `json:"owner_id"`
	WorkspaceID string  `json:"workspace_id"`
	TaskID      string  `json:"task_id"`
	CreatedAt   int64   `json:"created_at"`
	Files       []Entry `json:"files"`
}
type Manager struct{ Root string }

func (m *Manager) directory(owner, workspace, task string) (string, error) {
	if m.Root == "" || !safeID.MatchString(owner) || !safeID.MatchString(workspace) || !safeID.MatchString(task) {
		return "", errors.New("invalid archive scope")
	}
	return filepath.Join(m.Root, owner, workspace, task), nil
}
func (m *Manager) Manifest(owner, workspace, task string) (Manifest, error) {
	dir, e := m.directory(owner, workspace, task)
	if e != nil {
		return Manifest{}, e
	}
	f, e := os.Open(filepath.Join(dir, "manifest.json"))
	if e != nil {
		return Manifest{}, e
	}
	defer f.Close()
	var manifest Manifest
	e = json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&manifest)
	if e != nil {
		return manifest, e
	}
	if manifest.Version != 1 || manifest.OwnerID != owner || manifest.WorkspaceID != workspace || manifest.TaskID != task || len(manifest.Files) > MaxFiles {
		return Manifest{}, errors.New("archive manifest scope or version mismatch")
	}
	return manifest, nil
}
func (m *Manager) Capture(ctx context.Context, scope cubesandbox.Scope, task, sandbox string, source Source) (Manifest, error) {
	destination, e := m.directory(scope.OwnerID, scope.WorkspaceID, task)
	if e != nil {
		return Manifest{}, e
	}
	if existing, e := m.Manifest(scope.OwnerID, scope.WorkspaceID, task); e == nil {
		return existing, nil
	} else if !errors.Is(e, os.ErrNotExist) {
		return Manifest{}, e
	}
	parent := filepath.Dir(destination)
	if e = os.MkdirAll(parent, 0700); e != nil {
		return Manifest{}, e
	}
	temp, e := os.MkdirTemp(parent, ".archive-")
	if e != nil {
		return Manifest{}, e
	}
	defer os.RemoveAll(temp)
	manifest := Manifest{Version: 1, OwnerID: scope.OwnerID, WorkspaceID: scope.WorkspaceID, TaskID: task, CreatedAt: time.Now().Unix(), Files: []Entry{}}
	var total int64
	visited := map[string]bool{}
	entries := 0
	var collect func(string, int) error
	collect = func(directory string, depth int) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if depth > MaxDepth {
			return errors.New("workspace archive exceeds maximum directory depth")
		}
		files, e := source.Files(ctx, scope, sandbox, directory)
		if e != nil {
			return e
		}
		for _, file := range files {
			clean := path.Clean(file.Path)
			if path.Dir(clean) != directory || !strings.HasPrefix(clean, "/workspace/") || strings.ContainsRune(clean, 0) {
				return errors.New("provider returned an unsafe workspace path")
			}
			if strings.HasPrefix(path.Base(clean), ".") {
				continue
			}
			// Inputs already have independent durable receipts and downloads.
			// Re-archiving them would consume the smaller output budget on every
			// task, including tasks that never used those historical attachments.
			if clean == "/workspace/uploads" {
				continue
			}
			entries++
			if entries > MaxFiles*2 {
				return errors.New("workspace archive exceeds maximum directory entries")
			}
			if visited[clean] {
				return errors.New("provider returned a repeated workspace path")
			}
			visited[clean] = true
			if file.IsDir {
				if e = collect(clean, depth+1); e != nil {
					return e
				}
				continue
			}
			if len(manifest.Files) >= MaxFiles || file.Size < 0 || file.Size > MaxFileBytes || file.Size+total > MaxBytes {
				return errors.New("workspace archive exceeds file count or byte budget")
			}
			data, e := source.ReadFile(ctx, scope, sandbox, clean)
			if e != nil {
				return e
			}
			if len(data) > MaxFileBytes || total+int64(len(data)) > MaxBytes {
				return errors.New("workspace archive exceeds byte budget")
			}
			sum := sha256.Sum256(data)
			idSum := sha256.Sum256([]byte(clean))
			id := hex.EncodeToString(idSum[:])
			if e = writeSync(filepath.Join(temp, id), data); e != nil {
				return e
			}
			manifest.Files = append(manifest.Files, Entry{ID: id, Name: path.Base(clean), SourcePath: clean, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])})
			total += int64(len(data))
		}
		return nil
	}
	if e = collect("/workspace", 0); e != nil {
		return Manifest{}, fmt.Errorf("archive workspace: %w", e)
	}
	data, e := json.MarshalIndent(manifest, "", "  ")
	if e != nil {
		return Manifest{}, e
	}
	if e = writeSync(filepath.Join(temp, "manifest.json"), data); e != nil {
		return Manifest{}, e
	}
	if e = ctx.Err(); e != nil {
		return Manifest{}, e
	}
	if e = os.Rename(temp, destination); e != nil {
		if existing, readErr := m.Manifest(scope.OwnerID, scope.WorkspaceID, task); readErr == nil {
			return existing, nil
		}
		return Manifest{}, e
	}
	dir, e := os.Open(parent)
	if e != nil {
		return Manifest{}, e
	}
	defer dir.Close()
	if e = dir.Sync(); e != nil {
		return Manifest{}, e
	}
	return manifest, nil
}
func writeSync(path string, data []byte) error {
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	if _, e = f.Write(data); e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	return closeErr
}

// Open verifies the committed receipt before exposing an archived file. It
// remains available when the sandbox is paused or unreachable.
func (m *Manager) Open(owner, workspace, task, id string) (*os.File, Entry, error) {
	manifest, e := m.Manifest(owner, workspace, task)
	if e != nil {
		return nil, Entry{}, e
	}
	if !safeID.MatchString(id) {
		return nil, Entry{}, errors.New("invalid archive file ID")
	}
	var selected *Entry
	for i := range manifest.Files {
		if manifest.Files[i].ID == id {
			selected = &manifest.Files[i]
			break
		}
	}
	if selected == nil {
		return nil, Entry{}, os.ErrNotExist
	}
	dir, _ := m.directory(owner, workspace, task)
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, Entry{}, e
	}
	defer root.Close()
	file, e := root.Open(id)
	if e != nil {
		return nil, Entry{}, e
	}
	fail := func(e error) (*os.File, Entry, error) { file.Close(); return nil, Entry{}, e }
	info, e := file.Stat()
	if e != nil {
		return fail(e)
	}
	if !info.Mode().IsRegular() || info.Size() != selected.Size || info.Size() > MaxFileBytes {
		return fail(errors.New("archive file does not match its receipt"))
	}
	hash := sha256.New()
	if _, e = io.Copy(hash, io.LimitReader(file, MaxFileBytes+1)); e != nil {
		return fail(e)
	}
	if hex.EncodeToString(hash.Sum(nil)) != selected.SHA256 {
		return fail(errors.New("archive checksum mismatch"))
	}
	if _, e = file.Seek(0, io.SeekStart); e != nil {
		return fail(e)
	}
	return file, *selected, nil
}
