package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
)

// appsDB is a database at the shape before migration 320: no apps tables.
func appsDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestAppsMigrationAddsTheTablesAndIndexes(t *testing.T) {
	db := appsDB(t)
	m := migrationByName(t, "apps")
	if m.Version != 320 || LatestMigration() < m.Version {
		t.Fatalf("apps is migration %d, want 320 at or before the head (%d)", m.Version, LatestMigration())
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	for table, cols := range map[string][]string{
		"apps": {"name", "source", "trusted", "compose", "created_at", "updated_at"},
		"app_instances": {"id", "name", "app", "node_id", "storage_id", "desired", "generation", "state", "code", "message",
			"entry_port", "web_port", "gateway_port", "gateway_key_id", "gateway_key_cipher",
			"sandbox_available", "sandbox_reason", "sandbox_containers", "sandbox_memory_bytes", "created_at", "updated_at"},
	} {
		for _, col := range cols {
			if !db.Migrator().HasColumn(table, col) {
				t.Fatalf("%s.%s is missing", table, col)
			}
		}
	}
	for _, index := range []string{"idx_app_instances_node", "idx_app_instances_created", "idx_app_instances_name", "idx_app_instances_app", "idx_app_instances_entry_port", "idx_app_instances_gateway_key_id"} {
		if !db.Migrator().HasIndex(&AppInstance{}, index) {
			t.Fatalf("index %s is missing", index)
		}
	}
	// Entry port 0 repeats; an assigned one is unique.
	for i, port := range []int{0, 0, 28801} {
		row := AppInstance{ID: fmt.Sprintf("app-00000000000%d", i), Name: fmt.Sprintf("a%d", i), App: "x", Desired: "running", State: "pending", EntryPort: port}
		if err := db.Create(&row).Error; err != nil {
			t.Fatalf("insert entry port %d: %v", port, err)
		}
	}
	if err := db.Create(&AppInstance{ID: "app-000000000009", Name: "a9", App: "x", Desired: "running", State: "pending", EntryPort: 28801}).Error; err == nil {
		t.Fatal("a second instance took an assigned entry port")
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	var markers int64
	if err := db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers).Error; err != nil || markers != 1 {
		t.Fatalf("markers=%d err=%v", markers, err)
	}
}

func TestAppsMigrationRollsBackItsStepAndMarker(t *testing.T) {
	db := appsDB(t)
	m := migrationByName(t, "apps")
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return fmt.Errorf("injected failure after the schema change")
	}
	if err := migrateDB(db, []migration{failing}); err == nil {
		t.Fatal("the injected failure did not fail the migration")
	}
	for _, table := range []string{"apps", "app_instances"} {
		if db.Migrator().HasTable(table) {
			t.Fatalf("%s survived the rollback", table)
		}
	}
	var markers int64
	if err := db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers).Error; err != nil || markers != 0 {
		t.Fatalf("markers=%d err=%v, want 0", markers, err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("the retried migration failed: %v", err)
	}
	if !db.Migrator().HasTable("app_instances") {
		t.Fatal("the retried migration made no app_instances")
	}
}

// appsStore is a store with a secretbox (app gateway keys are sealed), an
// admin, and two nodes.
func appsStore(t *testing.T) (*Store, *Node, *Node) {
	t.Helper()
	st, err := Open("file:"+t.Name()+"-open?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	box, err := auth.NewSecretbox("apps-test-master-secret-0123456789")
	if err != nil {
		t.Fatal(err)
	}
	st.SetSecretbox(box)
	a, err := st.RegisterNode("node-a", HashToken("ta"), "host-a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.RegisterNode("node-b", HashToken("tb"), "host-b")
	if err != nil {
		t.Fatal(err)
	}
	return st, a, b
}

func putApp(t *testing.T, st *Store, name, compose string) approw.PutResult {
	t.Helper()
	put, err := st.PutApp(approw.App{Name: name, Source: approw.SourceImported, Compose: compose})
	if err != nil {
		t.Fatal(err)
	}
	return put
}

func newInstance(t *testing.T, st *Store, id, name, app string, node uint) approw.Instance {
	t.Helper()
	inst, err := st.CreateAppInstance(approw.NewInstance{ID: id, Name: name, App: app, NodeID: node, WebPort: 28200, GatewayPort: 28201, UserID: 1})
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

// Re-importing an app with other content gives its instances, and only its,
// a new generation; the same content writes nothing.
func TestPutAppReplacesAndBumpsOnlyThatAppsInstances(t *testing.T) {
	st, a, _ := appsStore(t)
	if put := putApp(t, st, "one", "v1"); !put.Created {
		t.Fatalf("first put = %+v", put)
	}
	putApp(t, st, "two", "v1")
	one := newInstance(t, st, "app-000000000001", "one", "one", a.ID)
	two := newInstance(t, st, "app-000000000002", "two", "two", a.ID)
	if _, err := st.SetAppServerState(one.ID, proto.AppFailed, proto.ErrorAppStart, "exited"); err != nil {
		t.Fatal(err)
	}
	if put := putApp(t, st, "one", "v1"); put.Created || put.Replaced || len(put.Bumped) != 0 {
		t.Fatalf("same content = %+v", put)
	}
	put := putApp(t, st, "one", "v2")
	if !put.Replaced || len(put.Bumped) != 1 || put.Bumped[0] != one.ID {
		t.Fatalf("new content = %+v", put)
	}
	got, _ := st.AppInstanceByID(one.ID)
	if got.Generation != 2 || got.State != approw.StatePending || got.Code != "" || got.Message != "" {
		t.Fatalf("bumped instance = %+v", got)
	}
	if other, _ := st.AppInstanceByID(two.ID); other.Generation != 1 {
		t.Fatalf("another app's instance was bumped: %+v", other)
	}
	if app, _ := st.AppByName("one"); app.Compose != "v2" {
		t.Fatalf("stored compose = %q", app.Compose)
	}
	if _, err := st.PutApp(approw.App{Name: "one", Source: approw.SourceBuiltin, Compose: "v3"}); !errors.Is(err, approw.ErrSourceConflict) {
		t.Fatalf("builtin over imported: %v", err)
	}
}

func TestDeleteAppRefusesWhileInstancesExist(t *testing.T) {
	st, a, _ := appsStore(t)
	putApp(t, st, "one", "v1")
	inst := newInstance(t, st, "app-000000000001", "one", "one", a.ID)
	if err := st.DeleteApp("one", approw.SourceImported); !errors.Is(err, approw.ErrInUse) {
		t.Fatalf("delete with an instance: %v", err)
	}
	if err := st.DeleteApp("one", approw.SourceBuiltin); !errors.Is(err, approw.ErrSourceConflict) {
		t.Fatalf("delete as builtin: %v", err)
	}
	if _, err := st.DeleteAppInstance(inst.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteApp("one", approw.SourceImported); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteApp("one", approw.SourceImported); !errors.Is(err, approw.ErrNotFound) || !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete again: %v", err)
	}
}

// An instance's gateway key authenticates, but it is managed with its
// instance: it is in nobody's key list, its prefix revokes nothing through
// the keys API, and it does not close an open gateway.
func TestAppGatewayKeyIsTheInstancesOwn(t *testing.T) {
	st, a, _ := appsStore(t)
	putApp(t, st, "one", "v1")
	if _, err := st.CreateAppInstance(approw.NewInstance{ID: "app-000000000001", Name: "one", App: "missing", NodeID: a.ID, UserID: 1}); !errors.Is(err, approw.ErrNotInstalled) {
		t.Fatalf("instance of an app not installed: %v", err)
	}
	inst := newInstance(t, st, "app-000000000001", "one", "one", a.ID)
	if _, err := st.CreateAppInstance(approw.NewInstance{ID: "app-000000000002", Name: "one", App: "one", NodeID: a.ID, UserID: 1}); !errors.Is(err, approw.ErrNameTaken) {
		t.Fatalf("taken name: %v", err)
	}
	key, err := st.AppGatewayKey(inst.ID)
	if err != nil || key == "" {
		t.Fatalf("key = %q, %v", key, err)
	}
	identity, err := st.ResolveAPIKey(key)
	if err != nil || identity.KeyID != inst.GatewayKeyID || identity.UserID != 1 {
		t.Fatalf("resolve = %+v %v", identity, err)
	}
	personal, _ := st.InTenant(DefaultTenantID).ListAPIKeys()
	mine, _ := st.InTenant(DefaultTenantID).UserAPIKeys(1)
	if len(personal) != 0 || len(mine) != 0 {
		t.Fatalf("app key listed: %d personal, %d of the user", len(personal), len(mine))
	}
	if _, err := st.InTenant(DefaultTenantID).APIKeyOwner(auth.PrefixOf(key)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("owner of the app key: %v", err)
	}
	if has, err := st.HasAnyAPIKeyContext(context.Background()); err != nil || has {
		t.Fatalf("app key counts as configured: %v %v", has, err)
	}
	if err := st.ResetAppGatewayKey(inst.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResolveAPIKey(key); err == nil {
		t.Fatal("the reset key still authenticates")
	}
	newKey, _ := st.AppGatewayKey(inst.ID)
	if newKey == key {
		t.Fatal("reset kept the key")
	}
	if got, _ := st.AppInstanceByID(inst.ID); got.Generation != 2 || got.State != approw.StatePending {
		t.Fatalf("after reset = %+v", got)
	}
	if _, err := st.DeleteAppInstance(inst.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResolveAPIKey(newKey); err == nil {
		t.Fatal("a deleted instance's key still authenticates")
	}
}

// Starting a stopped instance is a new generation; starting a running one
// is not; a restart always is; an offline node stays offline.
func TestSetAppDesiredGenerations(t *testing.T) {
	st, a, _ := appsStore(t)
	putApp(t, st, "one", "v1")
	inst := newInstance(t, st, "app-000000000001", "one", "one", a.ID)
	step := func(running, restart bool, wantDesired string, wantGen int64) {
		t.Helper()
		if err := st.SetAppDesired(inst.ID, running, restart); err != nil {
			t.Fatal(err)
		}
		got, _ := st.AppInstanceByID(inst.ID)
		if got.Desired != wantDesired || got.Generation != wantGen {
			t.Fatalf("desired %s gen %d, want %s %d", got.Desired, got.Generation, wantDesired, wantGen)
		}
	}
	step(true, false, approw.DesiredRunning, 1)
	step(false, false, approw.DesiredStopped, 1)
	step(true, false, approw.DesiredRunning, 2)
	step(true, true, approw.DesiredRunning, 3)
	if _, err := st.SetNodeAppsState(a.ID, []string{approw.StateNodeOffline}, true, approw.StateNodeOffline); err != nil {
		t.Fatal(err)
	}
	step(true, true, approw.DesiredRunning, 4)
	if got, _ := st.AppInstanceByID(inst.ID); got.State != approw.StateNodeOffline {
		t.Fatalf("restart on an offline node: %s", got.State)
	}
	if err := st.SetAppDesired("app-00000000000f", true, false); !errors.Is(err, approw.ErrNotFound) {
		t.Fatalf("missing instance: %v", err)
	}
}

// A report lands only on an instance of the node that sent it and never
// over a newer generation; each state and code is stored.
func TestApplyAppStatusesGuards(t *testing.T) {
	st, a, b := appsStore(t)
	putApp(t, st, "one", "v1")
	inst := newInstance(t, st, "app-000000000001", "one", "one", a.ID)
	report := func(node uint, gen int64, state, code string) approw.Instance {
		t.Helper()
		err := st.ApplyAppStatuses([]approw.StatusReport{{NodeID: node, Status: proto.AppStatus{ID: inst.ID, State: state, Generation: gen, Code: code,
			Sandbox: &proto.AppSandboxStatus{Available: true, Containers: 2, MemoryBytes: 64}}}})
		if err != nil {
			t.Fatal(err)
		}
		got, _ := st.AppInstanceByID(inst.ID)
		return got
	}
	if got := report(b.ID, 1, proto.AppRunning, ""); got.State != approw.StatePending {
		t.Fatalf("another node's report landed: %+v", got)
	}
	for _, tc := range []struct{ state, code string }{
		{proto.AppPulling, ""}, {proto.AppStarting, ""}, {proto.AppRunning, ""},
		{proto.AppFailed, proto.ErrorAppImagePull}, {proto.AppFailed, proto.ErrorAppMount}, {proto.AppFailed, proto.ErrorAppPortInUse},
		{proto.AppFailed, proto.ErrorAppStart}, {proto.AppFailed, proto.ErrorAppUnhealthy}, {proto.AppFailed, proto.ErrorAppRuntimeUnsupported},
		{proto.AppStopped, ""}, {proto.AppRemoving, ""},
	} {
		got := report(a.ID, 1, tc.state, tc.code)
		if got.State != tc.state || got.Code != tc.code || !got.Sandbox.Available || got.Sandbox.Containers != 2 {
			t.Fatalf("report %s/%s stored as %+v", tc.state, tc.code, got)
		}
	}
	if err := st.SetAppDesired(inst.ID, true, true); err != nil {
		t.Fatal(err)
	}
	if got := report(a.ID, 1, proto.AppRunning, ""); got.State != approw.StatePending {
		t.Fatalf("the old generation's report overwrote the new one: %+v", got)
	}
	if got := report(a.ID, 2, proto.AppRunning, ""); got.State != proto.AppRunning {
		t.Fatalf("the new generation's report: %+v", got)
	}
}

func TestNodeAppsStateFollowsTheNode(t *testing.T) {
	st, a, b := appsStore(t)
	putApp(t, st, "one", "v1")
	on := newInstance(t, st, "app-000000000001", "one", "one", a.ID)
	other := newInstance(t, st, "app-000000000002", "two", "one", b.ID)
	moved, err := st.SetNodeAppsState(a.ID, []string{approw.StateNodeOffline}, true, approw.StateNodeOffline)
	if err != nil || len(moved) != 1 || moved[0] != on.ID {
		t.Fatalf("offline moved %v, %v", moved, err)
	}
	if got, _ := st.AppInstanceByID(other.ID); got.State != approw.StatePending {
		t.Fatalf("another node's instance moved: %+v", got)
	}
	moved, err = st.SetNodeAppsState(a.ID, []string{approw.StateNodeOffline}, false, approw.StatePending)
	if err != nil || len(moved) != 1 {
		t.Fatalf("back moved %v, %v", moved, err)
	}
	if got, _ := st.AppInstanceByID(on.ID); got.State != approw.StatePending {
		t.Fatalf("back = %+v", got)
	}
}

func TestDeleteNodeRefusesWhileAppInstancesArePlacedOnIt(t *testing.T) {
	st, a, _ := appsStore(t)
	putApp(t, st, "one", "v1")
	inst := newInstance(t, st, "app-000000000001", "one", "one", a.ID)
	if err := st.DeleteNode(a.UUID); !errors.Is(err, ErrNodeHasAppInstances) {
		t.Fatalf("delete node: %v", err)
	}
	if _, err := st.DeleteAppInstance(inst.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteNode(a.UUID); err != nil {
		t.Fatal(err)
	}
}

// The per-node read, the list and the lookups by name and entry port use
// their indexes (no table scan, no sort of the table).
func TestAppQueriesUseIndexes(t *testing.T) {
	st, _, _ := appsStore(t)
	plan := func(query string, args ...any) string {
		t.Helper()
		rows, err := st.db.Raw("EXPLAIN QUERY PLAN "+query, args...).Rows()
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			out = append(out, detail)
		}
		return strings.Join(out, "; ")
	}
	for _, tc := range []struct {
		query string
		args  []any
		want  string
	}{
		{"SELECT * FROM app_instances WHERE node_id = ? ORDER BY id", []any{1}, "idx_app_instances_node"},
		{"SELECT * FROM app_instances ORDER BY created_at, id", nil, "idx_app_instances_created"},
		{"SELECT * FROM app_instances WHERE name = ?", []any{"x"}, "idx_app_instances_name"},
		{"SELECT * FROM app_instances WHERE entry_port > 0 AND entry_port = ?", []any{28801}, "idx_app_instances_entry_port"},
		{"SELECT count(*) FROM app_instances WHERE app = ?", []any{"x"}, "idx_app_instances_app"},
		{"SELECT * FROM apps ORDER BY name", nil, "sqlite_autoindex_apps_1"},
	} {
		got := plan(tc.query, tc.args...)
		if !strings.Contains(got, tc.want) || strings.Contains(got, "TEMP B-TREE") {
			t.Fatalf("%s: plan %q, want %s without a sort", tc.query, got, tc.want)
		}
	}
}
