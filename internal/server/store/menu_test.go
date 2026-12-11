package store

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/menu"
)

// Migration 318 creates the four menu tables empty, records its marker in the
// same transaction, runs again without effect, and leaves neither tables nor
// marker behind when it fails, so the next start applies it cleanly.
func TestConsoleMenuMigration(t *testing.T) {
	open := func(name string) *gorm.DB {
		db, err := gorm.Open(sqlite.Open(sharedMemoryDSN(t, name)), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
			t.Fatal(err)
		}
		return db
	}
	m := migrationByVersion(t, 318)
	tables := []any{&MenuState{}, &MenuGroupOverride{}, &MenuItemOverride{}, &MenuItemRole{}}

	db := open("console-menu")
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		if !db.Migrator().HasTable(table) {
			t.Fatalf("%T has no table", table)
		}
	}
	for _, col := range []string{"entry_id", "custom", "group_id", "position", "hidden", "label_en", "label_zh", "roles_set", "icon", "target_kind", "target_url", "target_path"} {
		if !db.Migrator().HasColumn("menu_items", col) {
			t.Fatalf("menu_items has no %s", col)
		}
	}
	for _, col := range []string{"entry_id", "custom", "position", "hidden", "label_en", "label_zh"} {
		if !db.Migrator().HasColumn("menu_groups", col) {
			t.Fatalf("menu_groups has no %s", col)
		}
	}
	for _, col := range []string{"revision", "landing_item", "updated_by", "updated_at"} {
		if !db.Migrator().HasColumn("menu_states", col) {
			t.Fatalf("menu_states has no %s", col)
		}
	}
	var marker SchemaMigration
	if err := db.First(&marker, 318).Error; err != nil || marker.Name != "console_menu" {
		t.Fatalf("marker = %+v err=%v", marker, err)
	}
	if err := db.Create(&MenuItemOverride{EntryID: "nodes", Hidden: true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("not idempotent: %v", err)
	}
	if err := db.Exec("DELETE FROM schema_migrations WHERE version = 318").Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("rerun without marker: %v", err)
	}
	var kept MenuItemOverride
	if err := db.First(&kept, "entry_id = ?", "nodes").Error; err != nil || !kept.Hidden {
		t.Fatalf("a rerun lost a row: %+v err=%v", kept, err)
	}

	rollback := open("console-menu-rollback")
	want := errors.New("injected console menu failure")
	failing := migration{Version: m.Version, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return want
	}}
	if err := applyMigration(rollback, failing); !errors.Is(err, want) {
		t.Fatalf("error = %v", err)
	}
	for _, table := range tables {
		if rollback.Migrator().HasTable(table) {
			t.Fatalf("%T survived the failed migration", table)
		}
	}
	var count int64
	if err := rollback.Model(&SchemaMigration{}).Where("version = ?", 318).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("marker count = %d err=%v", count, err)
	}
	if err := migrateDB(rollback, []migration{m}); err != nil || !rollback.Migrator().HasTable(&MenuState{}) {
		t.Fatalf("restart after rollback: err=%v", err)
	}
}

func intp(v int) *int { return &v }

// A save replaces the stored overrides and moves the revision; reading them
// back gives exactly what was saved, typed columns and role rows included.
func TestSaveMenuRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if rev, err := s.MenuRevision(); err != nil || rev != 0 {
		t.Fatalf("fresh revision = %d err=%v", rev, err)
	}
	empty, err := s.MenuOverrides()
	if err != nil || empty.Revision != 0 || len(empty.Groups)+len(empty.Items) != 0 || empty.Landing != "" {
		t.Fatalf("fresh overrides = %+v err=%v", empty, err)
	}
	o := menu.Overrides{
		Landing: "custom.wiki01",
		Groups: []menu.GroupOverride{
			{ID: "compute", Position: intp(0), Label: menu.Text{EN: "Hardware", ZH: "硬件"}},
			{ID: "custom.mine01", Custom: true, Position: intp(1), Label: menu.Text{EN: "Mine"}},
		},
		Items: []menu.ItemOverride{
			{ID: "nodes", Hidden: true},
			{ID: "logs", RolesSet: true, Roles: []menu.Role{menu.RoleAdmin}},
			{ID: "gpus", RolesSet: true, Roles: []menu.Role{}},
			{ID: "custom.wiki01", Custom: true, Group: "custom.mine01", Position: intp(0), Label: menu.Text{EN: "Wiki", ZH: "知识库"},
				Icon: "link", Target: menu.Target{Kind: menu.TargetExternal, URL: "https://wiki.example.com"}},
			{ID: "custom.dash01", Custom: true, Group: "custom.mine01", Position: intp(1), Label: menu.Text{ZH: "我的节点"},
				Icon: "nodes", Target: menu.Target{Kind: menu.TargetInternal, Path: "/nodes?status=offline"}},
		},
	}
	rev, err := s.SaveMenu(ctx, 0, o, nil, "alice")
	if err != nil || rev != 1 {
		t.Fatalf("save = %d err=%v", rev, err)
	}
	got, err := s.MenuOverrides()
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != 1 || got.UpdatedBy != "alice" || got.UpdatedAt.IsZero() || got.Landing != "custom.wiki01" {
		t.Fatalf("header = %+v", got)
	}
	want := o
	want.Revision, want.UpdatedBy, want.UpdatedAt = got.Revision, got.UpdatedBy, got.UpdatedAt
	// Rows come back by id.
	want.Groups = []menu.GroupOverride{o.Groups[0], o.Groups[1]}
	want.Items = []menu.ItemOverride{o.Items[4], o.Items[3], o.Items[2], o.Items[1], o.Items[0]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("read back\n got %+v\nwant %+v", got, want)
	}
	if rev, err := s.MenuRevision(); err != nil || rev != 1 {
		t.Fatalf("revision = %d err=%v", rev, err)
	}

	// A second save replaces, not merges.
	if _, err := s.SaveMenu(ctx, 1, menu.Overrides{Items: []menu.ItemOverride{{ID: "monitor", Label: menu.Text{EN: "Health"}}}}, nil, "bob"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.MenuOverrides()
	if len(got.Groups) != 0 || len(got.Items) != 1 || got.Items[0].ID != "monitor" || got.Landing != "" || got.UpdatedBy != "bob" {
		t.Fatalf("after replace = %+v", got)
	}
	var roles int64
	if err := s.db.Model(&MenuItemRole{}).Count(&roles).Error; err != nil || roles != 0 {
		t.Fatalf("role rows left = %d err=%v", roles, err)
	}
}

// Two administrators editing from the same revision: the second save is
// refused and changes nothing.
func TestSaveMenuRevisionConflict(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveMenu(ctx, 0, menu.Overrides{Items: []menu.ItemOverride{{ID: "nodes", Hidden: true}}}, nil, "alice"); err != nil {
		t.Fatal(err)
	}
	_, err := s.SaveMenu(ctx, 0, menu.Overrides{Items: []menu.ItemOverride{{ID: "gpus", Hidden: true}}}, nil, "bob")
	if !errors.Is(err, ErrMenuRevisionConflict) {
		t.Fatalf("stale save err = %v", err)
	}
	if _, err := s.ResetMenu(ctx, 7, "bob"); !errors.Is(err, ErrMenuRevisionConflict) {
		t.Fatalf("stale reset err = %v", err)
	}
	got, _ := s.MenuOverrides()
	if got.Revision != 1 || got.UpdatedBy != "alice" || len(got.Items) != 1 || got.Items[0].ID != "nodes" {
		t.Fatalf("after refused saves = %+v", got)
	}
}

// A save keeps the overrides of an extension's entries while the extension is
// away; a reset clears everything, those included.
func TestSaveMenuKeepsDormantAndResetClears(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	dormant := menu.ItemOverride{ID: "ext:audit:log", Group: "admin", Position: intp(0), RolesSet: true, Roles: []menu.Role{menu.RoleAdmin}}
	if _, err := s.SaveMenu(ctx, 0, menu.Overrides{Items: []menu.ItemOverride{dormant, {ID: "nodes", Hidden: true}}}, nil, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveMenu(ctx, 1, menu.Overrides{Items: []menu.ItemOverride{{ID: "gpus", Hidden: true}}}, []string{"ext:audit:log"}, "alice"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.MenuOverrides()
	if len(got.Items) != 2 || got.Items[0].ID != "ext:audit:log" || !reflect.DeepEqual(got.Items[0].Roles, []menu.Role{menu.RoleAdmin}) || got.Items[1].ID != "gpus" {
		t.Fatalf("after save with a dormant entry = %+v", got.Items)
	}
	rev, err := s.ResetMenu(ctx, 2, "carol")
	if err != nil || rev != 3 {
		t.Fatalf("reset = %d err=%v", rev, err)
	}
	got, _ = s.MenuOverrides()
	if got.Revision != 3 || got.UpdatedBy != "carol" || len(got.Items)+len(got.Groups) != 0 {
		t.Fatalf("after reset = %+v", got)
	}
	var roles int64
	if err := s.db.Model(&MenuItemRole{}).Count(&roles).Error; err != nil || roles != 0 {
		t.Fatalf("role rows left = %d err=%v", roles, err)
	}
}

// A save that fails halfway (here: two rows with one id) commits nothing: the
// overrides and the revision stay as they were.
func TestSaveMenuRollsBackOnFailure(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if _, err := s.SaveMenu(ctx, 0, menu.Overrides{Items: []menu.ItemOverride{{ID: "nodes", Hidden: true}}}, nil, "alice"); err != nil {
		t.Fatal(err)
	}
	broken := menu.Overrides{Items: []menu.ItemOverride{{ID: "gpus", Hidden: true}, {ID: "gpus"}}}
	if _, err := s.SaveMenu(ctx, 1, broken, nil, "bob"); err == nil {
		t.Fatal("a save with a duplicate row succeeded")
	}
	got, _ := s.MenuOverrides()
	if got.Revision != 1 || len(got.Items) != 1 || got.Items[0].ID != "nodes" {
		t.Fatalf("after a failed save = %+v", got)
	}
}
