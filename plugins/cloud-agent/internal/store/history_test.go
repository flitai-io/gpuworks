package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestRecentHistoryAndCompletePagedExport(t *testing.T) {
	s, e := Open(filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.DB.Close()
	ctx := context.Background()
	if e = s.CreateUser(ctx, User{ID: "u", Email: "history@test", PasswordHash: []byte("hash")}); e != nil {
		t.Fatal(e)
	}
	if e = s.CreateWorkspace(ctx, Workspace{ID: "w", UserID: "u", DeploymentID: "d"}); e != nil {
		t.Fatal(e)
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	for range 1001 {
		if _, e = tx.ExecContext(ctx, `INSERT INTO messages(workspace_id,role,content,created_at) VALUES('w','user','message',1)`); e != nil {
			tx.Rollback()
			t.Fatal(e)
		}
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	recent, e := s.Messages(ctx, "w")
	if e != nil || len(recent) != 1000 || recent[0].ID != 2 || recent[999].ID != 1001 {
		t.Fatalf("recent history is not latest rows: count=%d err=%v", len(recent), e)
	}
	through, e := s.LastMessageID(ctx, "w")
	if e != nil {
		t.Fatal(e)
	}
	count := 0
	var after int64
	for {
		page, e := s.MessagePage(ctx, "w", after, through)
		if e != nil {
			t.Fatal(e)
		}
		for _, message := range page {
			count++
			after = message.ID
		}
		if len(page) < ExportPageSize {
			break
		}
	}
	if count != 1001 {
		t.Fatalf("full export truncated to %d", count)
	}
}
