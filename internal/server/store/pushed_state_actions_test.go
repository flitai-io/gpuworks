package store

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store/pstate"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

// A database whose pushed state tables predate the action restrictions
// gains their table once, with its marker, and a failure after the table
// rolls both back.
//
//	go test -tags tenantguard -run TestActionRestrictionMigration ./internal/server/store/
func TestActionRestrictionMigrationCreatesTheTableOnceAndRollsBackWhole(t *testing.T) {
	s := newTestStore(t)
	t.Cleanup(func() { _ = s.Close() })
	m := migrationByName(t, "pushed_state_action_restrictions")
	if m.Version <= migrationByName(t, "pushed_state_tables").Version || m.Version > LatestMigration(false) {
		t.Fatalf("version %d is not after the pushed state tables, or past the head", m.Version)
	}
	if err := s.db.Migrator().DropTable(&pstate.ActionRestriction{}); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec("DELETE FROM schema_migrations WHERE version = ?", m.Version).Error; err != nil {
		t.Fatal(err)
	}

	boom := errors.New("after the table")
	failed := m
	failed.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return boom
	}
	if err := applyMigration(s.db, failed); !errors.Is(err, boom) {
		t.Fatalf("failed apply = %v", err)
	}
	if s.db.Migrator().HasTable(&pstate.ActionRestriction{}) {
		t.Fatal("rolled back migration left the action restriction table")
	}
	var markers int64
	s.db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers)
	if markers != 0 {
		t.Fatal("rolled back migration left its marker")
	}

	for range 2 {
		if err := migrateDB(s.db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	s.db.Model(&SchemaMigration{}).Where("version = ? AND name = ?", m.Version, m.Name).Count(&markers)
	if markers != 1 {
		t.Fatalf("markers = %d, want 1", markers)
	}
	cols, err := s.db.Migrator().ColumnTypes(&pstate.ActionRestriction{})
	if err != nil {
		t.Fatal(err)
	}
	var names, keys []string
	for _, c := range cols {
		names = append(names, c.Name())
		if pk, _ := c.PrimaryKey(); pk {
			keys = append(keys, c.Name())
		}
		if nullable, ok := c.Nullable(); ok && nullable && c.Name() == "allow" {
			t.Error("the allowed set is nullable")
		}
	}
	if want := []string{"owner", "tenant_id", "user_id", "default_member", "extension", "allow"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("pstate_action_restriction columns = %v, want %v", names, want)
	}
	if want := []string{"owner", "tenant_id", "user_id", "default_member", "extension"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("primary key = %v, want %v", keys, want)
	}
	dup := []pstate.ActionRestriction{{Owner: "acme", TenantID: 1, UserID: 7}, {Owner: "acme", TenantID: 1, UserID: 7}}
	if err := s.db.Create(&dup).Error; err == nil {
		t.Fatal("two rows of one owner's key were stored")
	}
}

func restrictionWrite(gen int64, rows ...pstate.ActionRestriction) pstate.TableWrite {
	const owner = "acme"
	w := pstate.TableWrite{Record: pstate.Owner{Owner: owner, Kind: extapi.KindActionRestrictions, Schema: 1, Generation: gen, Digest: "sha256:r"}, DeleteAll: true}
	for _, r := range rows {
		r.Owner = owner
		w.Insert.ActionRestrictions = append(w.Insert.ActionRestrictions, r)
	}
	return w
}

func storedRestrictions(t *testing.T, s *Store) []pstate.ActionRestriction {
	t.Helper()
	snap, err := s.LoadPushedState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return snap.Rows.ActionRestrictions
}

// The rows are replaced with their table, read back in key order with
// their sets (an empty set as none), survive a restart, and go with a
// clear and with their owner.
//
//	go test -tags tenantguard -run TestActionRestrictionsAreWrittenWhole ./internal/server/store/
func TestActionRestrictionsAreWrittenWholeAndSurviveAReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gpuworks.db")
	s, err := Open(path, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	first := restrictionWrite(1,
		pstate.ActionRestriction{TenantID: 1, UserID: 7, Allow: pstate.ActionSet{"deployments.read"}},
		pstate.ActionRestriction{TenantID: 1, Allow: pstate.ActionSet{"deployments.read", "nodes.read"}})
	if _, err := s.WritePushedState(ctx, &pstate.Batch{Tables: []pstate.TableWrite{first}}); err != nil {
		t.Fatal(err)
	}
	second := restrictionWrite(2,
		pstate.ActionRestriction{TenantID: 1, UserID: 7, Extension: "acme_reports", Allow: pstate.ActionSet{"acme_reports.read"}},
		pstate.ActionRestriction{TenantID: 2},
		pstate.ActionRestriction{TenantID: 1, Allow: pstate.ActionSet{"nodes.read"}})
	if _, err := s.WritePushedState(ctx, &pstate.Batch{Tables: []pstate.TableWrite{second}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(path, bus.New()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	want := []pstate.ActionRestriction{
		{Owner: "acme", TenantID: 1, Allow: pstate.ActionSet{"nodes.read"}},
		{Owner: "acme", TenantID: 1, UserID: 7, Extension: "acme_reports", Allow: pstate.ActionSet{"acme_reports.read"}},
		{Owner: "acme", TenantID: 2},
	}
	if got := storedRestrictions(t, s); !reflect.DeepEqual(got, want) {
		t.Fatalf("after reopen = %+v, want %+v", got, want)
	}
	var raw string
	if err := s.db.Raw("SELECT allow FROM pstate_action_restriction WHERE tenant_id = 2").Scan(&raw).Error; err != nil || raw != "[]" {
		t.Fatalf("an empty set is stored as %q, %v", raw, err)
	}
	if _, err := s.WritePushedState(ctx, &pstate.Batch{Clear: []pstate.OwnerKind{{Owner: "acme", Kind: extapi.KindActionRestrictions}}}); err != nil {
		t.Fatal(err)
	}
	if got := storedRestrictions(t, s); len(got) != 0 {
		t.Fatalf("a clear left %+v", got)
	}
	if _, err := s.WritePushedState(ctx, &pstate.Batch{Tables: []pstate.TableWrite{restrictionWrite(1, pstate.ActionRestriction{TenantID: 1})}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WritePushedState(ctx, &pstate.Batch{Uninstall: []string{"acme"}}); err != nil {
		t.Fatal(err)
	}
	if got := storedRestrictions(t, s); len(got) != 0 {
		t.Fatalf("uninstall left %+v", got)
	}
}

// A stored set that is not a JSON array of names does not load: pushed
// state refuses to start rather than read a restriction it cannot.
func TestAnUnreadableActionSetFailsTheLoad(t *testing.T) {
	s := newTestStore(t)
	t.Cleanup(func() { _ = s.Close() })
	if err := s.db.Exec("INSERT INTO pstate_action_restriction (owner, tenant_id, user_id, extension, allow) VALUES ('acme', 1, 0, '', '{')").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadPushedState(context.Background()); err == nil {
		t.Fatal("an unreadable action set loaded")
	}
}

// Migration 342 upgrades a pre-step-7 pstate_action_restriction table by
// adding default_member to the primary key, preserving existing rows with
// default_member=false, allowing a tenant hard row and a default_member row
// to coexist, and rolling back whole on failure.
func TestActionRestrictionDefaultMemberMigrationUpgradesOldSchema(t *testing.T) {
	s := newTestStore(t)
	t.Cleanup(func() { _ = s.Close() })
	m := migrationByName(t, "pushed_state_action_restrictions_default_member")
	if m.Version != 342 || m.Version > LatestMigration(false) {
		t.Fatalf("migration version = %d, head = %d", m.Version, LatestMigration(false))
	}
	// Recreate the pre-342 table without default_member and seed one row.
	if err := s.db.Migrator().DropTable(&pstate.ActionRestriction{}); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec("DELETE FROM schema_migrations WHERE version = ?", m.Version).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec(`CREATE TABLE pstate_action_restriction (
		owner text, tenant_id integer, user_id integer, extension text, allow text NOT NULL,
		PRIMARY KEY (owner, tenant_id, user_id, extension))`).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec(`INSERT INTO pstate_action_restriction (owner, tenant_id, user_id, extension, allow)
		VALUES ('acme', 1, 0, '', '["deployments.read"]')`).Error; err != nil {
		t.Fatal(err)
	}

	boom := errors.New("after rebuild")
	failed := m
	failed.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return boom
	}
	if err := applyMigration(s.db, failed); !errors.Is(err, boom) {
		t.Fatalf("failed apply = %v", err)
	}
	if s.db.Migrator().HasColumn(&pstate.ActionRestriction{}, "default_member") {
		t.Fatal("rolled back migration left default_member column")
	}

	for range 2 {
		if err := migrateDB(s.db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	// Existing row survived with default_member=false, and a default_member=true
	// row with the same (owner, tenant_id, 0, extension) can now coexist.
	fb := pstate.ActionRestriction{Owner: "acme", TenantID: 1, UserID: 0, DefaultMember: true, Extension: "", Allow: pstate.ActionSet{"models.read"}}
	if err := s.db.Create(&fb).Error; err != nil {
		t.Fatalf("insert default_member alongside hard row: %v", err)
	}
	if err := s.db.Create(&fb).Error; err == nil {
		t.Fatal("duplicate default_member row was stored")
	}
	got := storedRestrictions(t, s)
	want := []pstate.ActionRestriction{
		{Owner: "acme", TenantID: 1, UserID: 0, DefaultMember: false, Extension: "", Allow: pstate.ActionSet{"deployments.read"}},
		{Owner: "acme", TenantID: 1, UserID: 0, DefaultMember: true, Extension: "", Allow: pstate.ActionSet{"models.read"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after migration = %+v, want %+v", got, want)
	}
}

// Writing any default_member row persists the core feature marker
// pstate.actions.restrictions.default_member monotonically: it is never
// written before a default_member row is stored, and never lowered or removed
// when the row is cleared or replaced.
func TestDefaultMemberWritePersistsMonotonicCoreMarker(t *testing.T) {
	s := newTestStore(t)
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	hasMarker := func() (extapi.Marker, bool) {
		markers, err := s.PluginMarkers()
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range markers {
			if m.Name == ActionRestrictionDefaultMemberMarker {
				return m, true
			}
		}
		return extapi.Marker{}, false
	}

	// Non-default-member rows do not write the marker.
	if _, err := s.WritePushedState(ctx, &pstate.Batch{
		Tables: []pstate.TableWrite{restrictionWrite(2, pstate.ActionRestriction{TenantID: 1, Allow: pstate.ActionSet{"deployments.read"}})},
	}); err != nil {
		t.Fatal(err)
	}
	if m, ok := hasMarker(); ok {
		t.Fatalf("marker written without default_member row: %+v", m)
	}

	// A stale write carrying a default_member row and TableWrite.Markers must
	// not persist the marker.
	staleWrite := restrictionWrite(1, pstate.ActionRestriction{TenantID: 1, DefaultMember: true, Allow: pstate.ActionSet{"deployments.read"}})
	staleWrite.Markers = []pstate.Marker{{Name: ActionRestrictionDefaultMemberMarker, Version: 1, WrittenBy: "v27.0.0"}}
	res, err := s.WritePushedState(ctx, &pstate.Batch{Tables: []pstate.TableWrite{staleWrite}})
	if err != nil || len(res.Stale) != 1 {
		t.Fatalf("stale write = %+v, %v, want 1 stale", res, err)
	}
	if m, ok := hasMarker(); ok {
		t.Fatalf("marker written on stale default_member write: %+v", m)
	}

	// Writing a non-stale default_member row persists the marker at version 1.
	if _, err := s.WritePushedState(ctx, &pstate.Batch{
		Tables: []pstate.TableWrite{restrictionWrite(3,
			pstate.ActionRestriction{TenantID: 1, DefaultMember: true, Allow: pstate.ActionSet{"deployments.read"}})},
	}); err != nil {
		t.Fatal(err)
	}
	if m, ok := hasMarker(); !ok || m.Version != 1 {
		t.Fatalf("marker after default_member write = %+v (ok=%v)", m, ok)
	}

	// Clearing the table does not delete the marker.
	if _, err := s.WritePushedState(ctx, &pstate.Batch{
		Clear: []pstate.OwnerKind{{Owner: "acme", Kind: extapi.KindActionRestrictions}},
	}); err != nil {
		t.Fatal(err)
	}
	if m, ok := hasMarker(); !ok || m.Version != 1 {
		t.Fatalf("marker after clear = %+v (ok=%v)", m, ok)
	}

	// A higher stored version is never lowered by a later write.
	if _, err := s.WritePushedState(ctx, &pstate.Batch{
		Markers: []pstate.Marker{{Name: ActionRestrictionDefaultMemberMarker, Version: 2, WrittenBy: "v27.9.0"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WritePushedState(ctx, &pstate.Batch{
		Tables: []pstate.TableWrite{restrictionWrite(1,
			pstate.ActionRestriction{TenantID: 1, DefaultMember: true, Allow: pstate.ActionSet{"models.read"}})},
	}); err != nil {
		t.Fatal(err)
	}
	if m, ok := hasMarker(); !ok || m.Version != 2 || m.WrittenBy != "v27.9.0" {
		t.Fatalf("marker after higher version = %+v (ok=%v)", m, ok)
	}
}
