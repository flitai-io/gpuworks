package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

func TestAttachmentReservationsEnforceAtomicWorkspaceAndGlobalQuota(t *testing.T) {
	s, _ := runTestStore(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	results := make(chan error, 16)
	for i := range 16 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.ReserveAttachment(ctx, Attachment{ID: fmt.Sprintf("%064x", i+1), OwnerID: "owner", WorkspaceID: "a", Name: "same name"}, MaxAttachmentBytes)
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)
	accepted := 0
	for err := range results {
		if err == nil {
			accepted++
		} else if !errors.Is(err, ErrAttachmentQuota) {
			t.Fatal(err)
		}
	}
	if accepted != 8 {
		t.Fatal("workspace reservation race", accepted)
	}
	for index, w := range []string{"b", "c", "d"} {
		if w != "b" {
			if err := s.CreateWorkspace(ctx, Workspace{ID: w, UserID: "owner"}); err != nil {
				t.Fatal(err)
			}
		}
		for i := range 8 {
			if _, err := s.ReserveAttachment(ctx, Attachment{ID: fmt.Sprintf("%064x", 100+index*8+i), OwnerID: "owner", WorkspaceID: w, Name: "file"}, MaxAttachmentBytes); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.CreateWorkspace(ctx, Workspace{ID: "e", UserID: "owner"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReserveAttachment(ctx, Attachment{ID: fmt.Sprintf("%064x", 999), OwnerID: "owner", WorkspaceID: "e", Name: "file"}, 1); !errors.Is(err, ErrAttachmentQuota) {
		t.Fatal("global quota bypassed", err)
	}
}
func TestAttachmentMetadataAndFileCountBounds(t *testing.T) {
	s, _ := runTestStore(t)
	ctx := context.Background()
	for _, name := range []string{"", ".", "..", "../outside", "a/b", "a\\b", "a\x00b", "a\nb"} {
		if ValidAttachmentName(name) {
			t.Fatalf("unsafe filename accepted %q", name)
		}
	}
	for i := range MaxWorkspaceAttachments {
		if _, err := s.ReserveAttachment(ctx, Attachment{ID: fmt.Sprintf("%064x", i+1), OwnerID: "owner", WorkspaceID: "a", Name: "empty file"}, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ReserveAttachment(ctx, Attachment{ID: fmt.Sprintf("%064x", 999), OwnerID: "owner", WorkspaceID: "a", Name: "extra"}, 0); !errors.Is(err, ErrAttachmentQuota) {
		t.Fatal("zero-byte file count unbounded", err)
	}
	if _, err := s.ReserveAttachment(ctx, Attachment{ID: fmt.Sprintf("%064x", 998), OwnerID: "foreign", WorkspaceID: "b", Name: "foreign"}, 0); err == nil {
		t.Fatal("owner scope bypassed")
	}
	if err := s.Disable(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReserveAttachment(ctx, Attachment{ID: fmt.Sprintf("%064x", 997), OwnerID: "owner", WorkspaceID: "b", Name: "disabled"}, 0); err == nil {
		t.Fatal("disabled owner upload admitted")
	}
}
func TestAttachmentSchemaMigrationRollsBackAndRetries(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, q := range []string{`CREATE TABLE schema_version(version INTEGER PRIMARY KEY)`, `CREATE TRIGGER reject_attachment_marker BEFORE INSERT ON schema_version WHEN NEW.version=6 BEGIN SELECT RAISE(ABORT,'injected'); END`} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s := &Store{DB: db}
	ctx := context.Background()
	if err = s.EnsureAttachmentSchema(ctx); err == nil {
		t.Fatal("migration unexpectedly succeeded")
	}
	var count int
	if err = db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('attachment_receipts','run_attachments')`).Scan(&count); err != nil || count != 0 {
		t.Fatal("attachment schema survived rollback", err)
	}
	if _, err = db.Exec(`DROP TRIGGER reject_attachment_marker`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.EnsureAttachmentSchema(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.QueryRow(`SELECT COUNT(*) FROM schema_version WHERE version=6`).Scan(&count); err != nil || count != 1 {
		t.Fatal("migration marker not idempotent", err)
	}
}
