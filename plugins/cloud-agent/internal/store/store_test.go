package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
)

func TestMigrationFromOriginalSchemaPreservesWorkspace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, e := sql.Open("sqlite", path)
	if e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{`CREATE TABLE workspaces(id TEXT PRIMARY KEY,user_id TEXT NOT NULL,deployment_id TEXT NOT NULL,created_at INTEGER NOT NULL)`, `INSERT INTO workspaces VALUES('w','u','d',123)`, `CREATE TABLE leases(workspace_id TEXT PRIMARY KEY,sandbox_id TEXT NOT NULL,operation_id TEXT NOT NULL,state TEXT NOT NULL,last_active INTEGER NOT NULL,error TEXT NOT NULL DEFAULT '')`, `INSERT INTO leases VALUES('w','s','op','running',123,'')`} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	db.Close()
	s, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	w, e := s.WorkspaceByID(context.Background(), "w")
	if e != nil || w.DeploymentID != "d" || w.CreatedAt != 123 {
		t.Fatalf("old workspace lost: %+v %v", w, e)
	}
	lease, e := s.Lease(context.Background(), "w")
	if e != nil || lease.OperationID != "op" || lease.BrokerGeneration != "" {
		t.Fatalf("old lease changed: %+v %v", lease, e)
	}
	s.DB.Close()
	s, e = Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.DB.Close()
	var count int
	if e = s.DB.QueryRow(`SELECT COUNT(*) FROM schema_version WHERE version=3`).Scan(&count); e != nil || count != 1 {
		t.Fatalf("marker %d %v", count, e)
	}
}
func TestDisableRevokesAllSessions(t *testing.T) {
	s, e := Open(filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.DB.Close()
	ctx := context.Background()
	if e = s.CreateUser(ctx, User{ID: "u", Email: "a@test", PasswordHash: []byte("hash")}); e != nil {
		t.Fatal(e)
	}
	if e = s.NewSession(ctx, "session", "u", 9999999999); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Session(ctx, "session"); e != nil {
		t.Fatal(e)
	}
	if e = s.Disable(ctx, "u"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Session(ctx, "session"); e == nil {
		t.Fatal("disabled account session remained valid")
	}
}

func TestConcurrentFirstEntryKeepsOneWorkspace(t *testing.T) {
	s, e := Open(filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.DB.Close()
	ctx := context.Background()
	if e = s.CreateUser(ctx, User{ID: "u", Email: "user@test", PasswordHash: []byte("hash")}); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	ids := make(chan string, 8)
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w, e := s.EnsureWorkspace(ctx, Workspace{ID: string(rune('a' + i)), UserID: "u", DeploymentID: "d", Model: ModelSnapshot{InstanceEpoch: "epoch"}})
			if e != nil {
				t.Error(e)
				return
			}
			ids <- w.ID
		}(i)
	}
	wg.Wait()
	close(ids)
	first := ""
	for id := range ids {
		if first == "" {
			first = id
		}
		if id != first {
			t.Fatal("concurrent entry created duplicate workspaces")
		}
	}
	workspaces, e := s.Workspaces(ctx, "u")
	if e != nil || len(workspaces) != 1 {
		t.Fatalf("workspace count %d %v", len(workspaces), e)
	}
}

func TestConcurrentTaskAdmissionDoesNotDuplicateSubmission(t *testing.T) {
	s, e := Open(filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.DB.Close()
	ctx := context.Background()
	if e = s.CreateUser(ctx, User{ID: "owner", Email: "task@test", PasswordHash: []byte("hash")}); e != nil {
		t.Fatal(e)
	}
	if e = s.CreateWorkspace(ctx, Workspace{ID: "workspace", UserID: "owner", DeploymentID: "d"}); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results <- s.StartTask(ctx, Task{ID: string(rune('a' + i)), WorkspaceID: "workspace", State: "running"})
		}(i)
	}
	wg.Wait()
	close(results)
	accepted := 0
	for e := range results {
		if e == nil {
			accepted++
		} else if e != ErrTaskActive {
			t.Fatal(e)
		}
	}
	if accepted != 1 {
		t.Fatalf("accepted %d concurrent tasks", accepted)
	}
}
