// Package attachments receives durable binary inputs independently of sandbox
// capacity. Runtime transfer happens only for attachment IDs bound to a run.
package attachments

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"sync"

	"golang.org/x/sys/unix"
	"gpuworks.ai/cloud-agent/internal/store"
)

var ErrTooLarge = errors.New("attachment exceeds declared length or 32 MiB limit")

type Manager struct {
	Store      *store.Store
	root, lock *os.File
	mu         sync.RWMutex
	closed     bool
	lifetime   context.Context
}

// New obtains an exclusive storage lock before recovering interrupted receipts.
// No other receiver can be active while startup removes its known staging files.
func New(ctx context.Context, root string, db *store.Store) (*Manager, error) {
	if db == nil || ctx == nil {
		return nil, errors.New("attachment store and lifetime context required")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	m := &Manager{Store: db, root: os.NewFile(uintptr(fd), "attachment-root"), lifetime: ctx}
	fail := func(err error) (*Manager, error) { m.Close(); return nil, err }
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil || int(st.Uid) != os.Geteuid() || st.Mode&0077 != 0 {
		return fail(errors.New("attachment root must be private and owned by service user"))
	}
	lockfd, err := unix.Openat(fd, ".lock", unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return fail(err)
	}
	m.lock = os.NewFile(uintptr(lockfd), "attachment-lock")
	if err = unix.Flock(lockfd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fail(errors.New("attachment receiver is already active"))
	}
	pending, err := db.AttachmentCleanup(ctx)
	if err != nil {
		return fail(err)
	}
	for _, a := range pending {
		if err = m.cleanup(a); err != nil {
			return fail(err)
		}
		if a.State == "deleting" {
			err = db.FinishAttachmentDelete(ctx, a.ID)
		} else {
			err = db.FailAttachment(ctx, a.ID, "upload interrupted before durable receipt; upload again")
		}
		if err != nil {
			return fail(err)
		}
	}
	return m, nil
}
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	if m.lock != nil {
		m.lock.Close()
	}
	if m.root != nil {
		return m.root.Close()
	}
	return nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
func (m *Manager) Receive(ctx context.Context, owner, workspace, name string, reader io.Reader, sizeHint int64) (a store.Attachment, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return a, errors.New("attachment receiver closed")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(m.lifetime, cancel)
	defer stop()
	if !store.ValidAttachmentName(name) {
		return a, errors.New("invalid attachment filename")
	}
	if sizeHint > store.MaxAttachmentBytes {
		return a, ErrTooLarge
	}
	reserved := sizeHint
	if reserved < 0 {
		reserved = store.MaxAttachmentBytes
	}
	var id [32]byte
	if _, err = rand.Read(id[:]); err != nil {
		return a, err
	}
	a = store.Attachment{ID: hex.EncodeToString(id[:]), OwnerID: owner, WorkspaceID: workspace, Name: name}
	a, err = m.Store.ReserveAttachment(ctx, a, reserved)
	if err != nil {
		return a, err
	}
	retainFiles := false
	defer func() {
		if !retainFiles {
			cleanupErr := m.cleanup(a)
			if cleanupErr == nil {
				_ = m.Store.FailAttachment(context.WithoutCancel(ctx), a.ID, "upload failed before durable receipt; upload again")
			}
		}
	}()
	parent, dir, err := m.directory(a, true)
	if err != nil {
		return a, err
	}
	defer unix.Close(parent)
	defer unix.Close(dir)
	if err = unix.Fsync(parent); err != nil {
		return a, err
	}
	if err = unix.Fsync(int(m.root.Fd())); err != nil {
		return a, err
	}
	fd, err := unix.Openat(dir, "payload.tmp", unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return a, err
	}
	f := os.NewFile(uintptr(fd), "attachment-stage")
	defer f.Close()
	hash := sha256.New()
	count, err := io.CopyBuffer(io.MultiWriter(f, hash), io.LimitReader(contextReader{ctx, reader}, reserved+1), make([]byte, 64<<10))
	if err != nil {
		return a, err
	}
	if count > reserved {
		return a, ErrTooLarge
	}
	if sizeHint >= 0 && count != sizeHint {
		return a, errors.New("attachment body length differs from declared length")
	}
	if err = f.Sync(); err != nil {
		return a, err
	}
	if err = f.Close(); err != nil {
		return a, err
	}
	if err = unix.Renameat2(dir, "payload.tmp", dir, "blob", unix.RENAME_NOREPLACE); err != nil {
		return a, err
	}
	if err = unix.Fsync(dir); err != nil {
		return a, err
	}
	a.Size = count
	a.SHA256 = hex.EncodeToString(hash.Sum(nil))
	ready, err := m.Store.CompleteAttachment(ctx, a)
	if err != nil {
		// A commit error is not permission to remove a potentially committed blob.
		observed, readErr := m.Store.AttachmentReceiptState(context.WithoutCancel(ctx), owner, workspace, a.ID)
		if readErr == nil && observed == "ready" {
			retainFiles = true
			a.State = "ready"
			return a, nil
		}
		if readErr != nil {
			retainFiles = true
		} // preserve files when commit state cannot be observed
		return a, err
	}
	retainFiles = true
	return ready, nil
}

type openBlob struct {
	file    *os.File
	release func()
	once    sync.Once
}

func (f *openBlob) Read(p []byte) (int, error) { return f.file.Read(p) }
func (f *openBlob) Close() error {
	var err error
	f.once.Do(func() { err = f.file.Close(); f.release() })
	return err
}
func (m *Manager) Open(ctx context.Context, owner, workspace, id string) (store.Attachment, io.ReadCloser, error) {
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return store.Attachment{}, nil, errors.New("attachment receiver closed")
	}
	a, err := m.Store.Attachment(ctx, owner, workspace, id)
	if err != nil {
		m.mu.RUnlock()
		return a, nil, err
	}
	if a.State != "ready" {
		m.mu.RUnlock()
		return a, nil, store.ErrAttachmentConflict
	}
	file, err := m.blob(a)
	if err != nil {
		m.mu.RUnlock()
		return a, nil, err
	}
	return a, &openBlob{file: file, release: m.mu.RUnlock}, nil
}
func (m *Manager) Delete(ctx context.Context, owner, workspace, id string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return errors.New("attachment receiver closed")
	}
	a, err := m.Store.BeginAttachmentDelete(ctx, owner, workspace, id)
	if err != nil {
		return err
	}
	if err = m.cleanup(a); err != nil {
		return err
	}
	return m.Store.FinishAttachmentDelete(ctx, a.ID)
}
func Target(a store.Attachment) string { return path.Join("/workspace/uploads", a.ID, a.Name) }

// SyncRun verifies each local immutable blob before handing a bounded reader to
// the runtime writer. The provider must also verify size/digest and never replace
// a different file at the deterministic target. A retry uses the same targets.
func (m *Manager) SyncRun(ctx context.Context, taskID string, write func(context.Context, store.Attachment, io.Reader) error) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return nil, errors.New("attachment receiver closed")
	}
	if write == nil {
		return nil, errors.New("attachment writer required")
	}
	entries, err := m.Store.RunAttachments(ctx, taskID)
	if err != nil {
		return nil, err
	}
	paths := []string{}
	for _, a := range entries {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		file, openErr := m.blob(a)
		if openErr != nil {
			return nil, openErr
		}
		err = write(ctx, a, io.LimitReader(file, a.Size))
		file.Close()
		if err != nil {
			return nil, err
		}
		paths = append(paths, Target(a))
	}
	return paths, nil
}
