package attachments

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/store"
)

func fixture(t *testing.T) (*Manager, *store.Store, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "attachments")
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.DB.Close() })
	ctx := context.Background()
	for _, u := range []string{"owner", "other"} {
		if err = db.CreateUser(ctx, store.User{ID: u, Email: u + "@test", PasswordHash: []byte("hash")}); err != nil {
			t.Fatal(err)
		}
	}
	for _, w := range []store.Workspace{{ID: "workspace", UserID: "owner"}, {ID: "second", UserID: "owner"}, {ID: "foreign", UserID: "other"}} {
		if err = db.CreateWorkspace(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	m, err := New(ctx, root, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	return m, db, root
}
func receive(t *testing.T, m *Manager, name string, data []byte) store.Attachment {
	t.Helper()
	a, err := m.Receive(context.Background(), "owner", "workspace", name, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return a
}
func read(t *testing.T, m *Manager, a store.Attachment) []byte {
	t.Helper()
	_, file, err := m.Open(context.Background(), "owner", "workspace", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
func TestReceivePreservesBinaryChineseAndDuplicateNames(t *testing.T) {
	m, db, _ := fixture(t)
	payload := bytes.Repeat([]byte{0, 255, 128, 'x', '\n'}, (4<<20)/5+13)
	a := receive(t, m, "中文 空格.bin", payload)
	b := receive(t, m, "中文 空格.bin", []byte("different"))
	if a.ID == b.ID || a.Name != "中文 空格.bin" || a.State != "ready" || !bytes.Equal(read(t, m, a), payload) || string(read(t, m, b)) != "different" {
		t.Fatal("binary/name/id identity lost")
	}
	sum := sha256.Sum256(payload)
	if a.SHA256 != hex.EncodeToString(sum[:]) || a.Size != int64(len(payload)) {
		t.Fatal("receipt hash or size wrong")
	}
	for _, scope := range [][2]string{{"other", "workspace"}, {"owner", "second"}, {"other", "foreign"}} {
		if _, _, err := m.Open(context.Background(), scope[0], scope[1], a.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("attachment scope bypass", err)
		}
	}
	items, used, err := db.Attachments(context.Background(), "owner", "workspace")
	if err != nil || len(items) != 2 || used != int64(len(payload)+len("different")) {
		t.Fatal("quota receipt wrong", used, err)
	}
}
func TestRunAttachmentBindingIdempotencyAndSyncRetry(t *testing.T) {
	m, db, _ := fixture(t)
	ctx := context.Background()
	a := receive(t, m, "source 中文.txt", []byte{0, 255, 1})
	b := receive(t, m, "source 中文.txt", []byte("other"))
	task := store.Task{ID: "run", WorkspaceID: "workspace"}
	original, created, err := db.SubmitRunWithAttachments(ctx, task, "key", "inspect", []string{a.ID})
	if err != nil || !created {
		t.Fatal(err)
	}
	retry, created, err := db.SubmitRunWithAttachments(ctx, store.Task{ID: "retry", WorkspaceID: task.WorkspaceID}, "key", "inspect", []string{a.ID})
	if err != nil || created || retry.ID != original.ID {
		t.Fatal("bound retry duplicated", err)
	}
	if _, _, err = db.SubmitRunWithAttachments(ctx, task, "key", "inspect", []string{b.ID}); !errors.Is(err, store.ErrRunKeyConflict) {
		t.Fatal("attachment payload conflict accepted", err)
	}
	if input, err := db.RunInput(ctx, task.ID); err != nil || input != "inspect" {
		t.Fatal("attachment projection changed durable input", err)
	}
	messages, err := db.Messages(ctx, task.WorkspaceID)
	if err != nil || len(messages) != 1 || !strings.Contains(messages[0].Content, "source 中文.txt") {
		t.Fatal("attachment reference missing from history", err)
	}
	attempts := 0
	transfer := func(_ context.Context, item store.Attachment, r io.Reader) error {
		attempts++
		data, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		if item.ID != a.ID || !bytes.Equal(data, []byte{0, 255, 1}) {
			t.Error("transfer input altered")
		}
		if attempts == 1 {
			return errors.New("transient transfer failure")
		}
		return nil
	}
	if _, err = m.SyncRun(ctx, task.ID, transfer); err == nil {
		t.Fatal("transfer failure hidden")
	}
	paths, err := m.SyncRun(ctx, task.ID, transfer)
	if err != nil || len(paths) != 1 || paths[0] != "/workspace/uploads/"+a.ID+"/source 中文.txt" {
		t.Fatal("retry target changed", paths, err)
	}
	if err = m.Delete(ctx, "owner", "workspace", a.ID); !errors.Is(err, store.ErrAttachmentConflict) {
		t.Fatal("bound input deleted", err)
	}
	if err = m.Delete(ctx, "owner", "workspace", b.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = m.Open(ctx, "owner", "workspace", b.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("deleted attachment still visible", err)
	}
}
func TestAttachmentBindingRollsBackAndRejectsForeignScope(t *testing.T) {
	m, db, _ := fixture(t)
	ctx := context.Background()
	a := receive(t, m, "input.bin", []byte("input"))
	if _, _, err := db.SubmitRunWithAttachments(ctx, store.Task{ID: "foreign-run", WorkspaceID: "foreign"}, "key", "inspect", []string{a.ID}); err == nil {
		t.Fatal("foreign workspace attachment bound")
	}
	if _, err := db.DB.Exec(`CREATE TRIGGER reject_accept BEFORE INSERT ON run_events WHEN NEW.type='run.accepted' BEGIN SELECT RAISE(ABORT,'injected'); END`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.SubmitRunWithAttachments(ctx, store.Task{ID: "run", WorkspaceID: "workspace"}, "key", "inspect", []string{a.ID}); err == nil {
		t.Fatal("run committed despite event failure")
	}
	var count int
	if err := db.DB.QueryRow(`SELECT COUNT(*) FROM run_attachments`).Scan(&count); err != nil || count != 0 {
		t.Fatal("binding survived rollback", err)
	}
	if err := m.Delete(ctx, "owner", "workspace", a.ID); err != nil {
		t.Fatal("failed submission pinned input", err)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }
func TestAttachmentSizeLimitsAreStreamingAndFailedQuotaReleased(t *testing.T) {
	m, db, _ := fixture(t)
	ctx := context.Background()
	if _, err := m.Receive(ctx, "owner", "workspace", "large", io.LimitReader(zeros{}, store.MaxAttachmentBytes+1), store.MaxAttachmentBytes+1); !errors.Is(err, ErrTooLarge) {
		t.Fatal("known oversized file accepted", err)
	}
	a, err := m.Receive(ctx, "owner", "workspace", "exact", io.LimitReader(zeros{}, store.MaxAttachmentBytes), store.MaxAttachmentBytes)
	if err != nil || a.Size != store.MaxAttachmentBytes {
		t.Fatal("32 MiB boundary rejected", err)
	}
	if err = m.Delete(ctx, "owner", "workspace", a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Receive(ctx, "owner", "workspace", "unknown-too-large", io.LimitReader(zeros{}, store.MaxAttachmentBytes+1), -1); !errors.Is(err, ErrTooLarge) {
		t.Fatal("streamed oversized file accepted", err)
	}
	_, used, err := db.Attachments(ctx, "owner", "workspace")
	if err != nil || used != 0 {
		t.Fatal("failed upload retained byte reservation", used, err)
	}
}
func TestAttachmentStartupRecoversOnlyReceiptsAndHoldsExclusiveLock(t *testing.T) {
	m, db, root := fixture(t)
	ctx := context.Background()
	a := store.Attachment{ID: strings.Repeat("a", 64), OwnerID: "owner", WorkspaceID: "workspace", Name: "interrupted"}
	if _, err := db.ReserveAttachment(ctx, a, 32); err != nil {
		t.Fatal(err)
	}
	owner, dir, err := m.directory(a, true)
	if err != nil {
		t.Fatal(err)
	}
	os.NewFile(uintptr(owner), "owner").Close()
	os.NewFile(uintptr(dir), "dir").Close()
	temp := filepath.Join(root, ownerDirectory(a.OwnerID), a.ID, "payload.tmp")
	if err = os.WriteFile(temp, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	if second, err := New(ctx, root, db); err == nil {
		second.Close()
		t.Fatal("second receiver acquired storage lock")
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(ctx, root, db)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	recovered, err := db.Attachment(ctx, "owner", "workspace", a.ID)
	if err != nil || recovered.State != "failed" {
		t.Fatal("interrupted receipt not settled", err)
	}
	if _, err = os.Stat(temp); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial bytes retained", err)
	}
	_, used, err := db.Attachments(ctx, "owner", "workspace")
	if err != nil || used != 0 {
		t.Fatal("crash reservation not released", used, err)
	}
}
func TestAttachmentCloseWaitsForOpenReader(t *testing.T) {
	m, db, root := fixture(t)
	a := receive(t, m, "open", []byte("data"))
	_, reader, err := m.Open(context.Background(), "owner", "workspace", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- m.Close() }()
	select {
	case <-closed:
		t.Fatal("manager released lock while reader active")
	case <-time.After(20 * time.Millisecond):
	}
	if second, err := New(context.Background(), root, db); err == nil {
		second.Close()
		t.Fatal("new process entered before active reader closed")
	}
	reader.Close()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("close did not finish after reader closed")
	}
}
func TestAttachmentRejectsDirectoryAndBlobSymlinks(t *testing.T) {
	m, _, root := fixture(t)
	outside := t.TempDir()
	external := filepath.Join(outside, "file")
	if err := os.WriteFile(external, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	ownerPath := filepath.Join(root, ownerDirectory("owner"))
	if err := os.Symlink(outside, ownerPath); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Receive(context.Background(), "owner", "workspace", "unsafe", strings.NewReader("x"), 1); err == nil {
		t.Fatal("symlink owner directory followed")
	}
	if err := os.Remove(ownerPath); err != nil {
		t.Fatal(err)
	}
	a := receive(t, m, "safe", []byte("original"))
	blob := filepath.Join(root, ownerDirectory("owner"), a.ID, "blob")
	if err := os.Remove(blob); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, blob); err != nil {
		t.Fatal(err)
	}
	if _, file, err := m.Open(context.Background(), "owner", "workspace", a.ID); err == nil {
		file.Close()
		t.Fatal("symlink blob followed")
	}
	if err := m.Delete(context.Background(), "owner", "workspace", a.ID); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(external)
	if err != nil || string(data) != "original" {
		t.Fatal("cleanup touched external resource", err)
	}
}

func TestReceiptFailureDoesNotPublishOrConsumeQuota(t *testing.T) {
	m, db, _ := fixture(t)
	ctx := context.Background()
	if _, err := db.DB.Exec(`CREATE TRIGGER reject_ready BEFORE UPDATE ON attachment_receipts WHEN NEW.state='ready' BEGIN SELECT RAISE(ABORT,'injected'); END`); err != nil {
		t.Fatal(err)
	}
	a, err := m.Receive(ctx, "owner", "workspace", "retry.bin", strings.NewReader("content"), 7)
	if err == nil {
		t.Fatal("receipt failure hidden")
	}
	receipt, err := db.Attachment(ctx, "owner", "workspace", a.ID)
	if err != nil || receipt.State != "failed" {
		t.Fatal("failed receipt not recoverable", err)
	}
	if _, _, err = m.Open(ctx, "owner", "workspace", a.ID); !errors.Is(err, store.ErrAttachmentConflict) {
		t.Fatal("uncommitted blob became downloadable", err)
	}
	_, used, err := db.Attachments(ctx, "owner", "workspace")
	if err != nil || used != 0 {
		t.Fatal("receipt failure consumed quota", used, err)
	}
	if _, err = db.DB.Exec(`DROP TRIGGER reject_ready`); err != nil {
		t.Fatal(err)
	}
	b := receive(t, m, "retry.bin", []byte("content"))
	if string(read(t, m, b)) != "content" {
		t.Fatal("retry did not preserve content")
	}
}
func TestDeleteTombstoneRetainsQuotaUntilOwnedDirectoryCleanup(t *testing.T) {
	m, db, root := fixture(t)
	ctx := context.Background()
	a := receive(t, m, "delete", []byte("data"))
	extra := filepath.Join(root, ownerDirectory("owner"), a.ID, "unknown-file")
	if err := os.WriteFile(extra, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, "owner", "workspace", a.ID); err == nil {
		t.Fatal("cleanup silently removed unknown files")
	}
	receipt, err := db.Attachment(ctx, "owner", "workspace", a.ID)
	if err != nil || receipt.State != "deleting" {
		t.Fatal("missing deletion tombstone", err)
	}
	_, used, err := db.Attachments(ctx, "owner", "workspace")
	if err != nil || used != 4 {
		t.Fatal("quota released before cleanup", used, err)
	}
	if err = os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(ctx, root, db)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if _, err = db.Attachment(ctx, "owner", "workspace", a.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("deletion not recovered", err)
	}
}

type gatedUpload struct {
	once    sync.Once
	entered chan struct{}
	release chan struct{}
	reader  io.Reader
}

func (g *gatedUpload) Read(p []byte) (int, error) {
	g.once.Do(func() { close(g.entered) })
	<-g.release
	return g.reader.Read(p)
}
func TestReceiverCloseWaitsForActiveCopyAndDisabledCommitReleasesQuota(t *testing.T) {
	for _, disable := range []bool{false, true} {
		t.Run(map[bool]string{false: "close-waits", true: "disabled-before-commit"}[disable], func(t *testing.T) {
			m, db, root := fixture(t)
			gate := &gatedUpload{entered: make(chan struct{}), release: make(chan struct{}), reader: strings.NewReader("data")}
			var once sync.Once
			unblock := func() { once.Do(func() { close(gate.release) }) }
			defer unblock()
			type outcome struct {
				a   store.Attachment
				err error
			}
			done := make(chan outcome, 1)
			go func() {
				a, err := m.Receive(context.Background(), "owner", "workspace", "blocked", gate, 4)
				done <- outcome{a, err}
			}()
			<-gate.entered
			closed := make(chan error, 1)
			if disable {
				if err := db.Disable(context.Background(), "owner"); err != nil {
					t.Fatal(err)
				}
			} else {
				go func() { closed <- m.Close() }()
				select {
				case <-closed:
					t.Fatal("manager released receiver while copy active")
				case <-time.After(20 * time.Millisecond):
				}
				if other, err := New(context.Background(), root, db); err == nil {
					other.Close()
					t.Fatal("new receiver cleaned active copy")
				}
			}
			unblock()
			out := <-done
			if disable {
				if out.err == nil {
					t.Fatal("disabled owner committed receipt")
				}
				state, err := db.AttachmentReceiptState(context.Background(), "owner", "workspace", out.a.ID)
				if err != nil || state != "failed" {
					t.Fatal("disabled upload reservation stranded", state, err)
				}
				var used int64
				if err = db.DB.QueryRow(`SELECT COALESCE(SUM(reserved_bytes),0) FROM attachment_receipts`).Scan(&used); err != nil || used != 0 {
					t.Fatal("disabled upload retained quota", used, err)
				}
			} else {
				if out.err != nil {
					t.Fatal(out.err)
				}
				select {
				case err := <-closed:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(time.Second):
					t.Fatal("manager close stuck after copy exit")
				}
			}
		})
	}
}
