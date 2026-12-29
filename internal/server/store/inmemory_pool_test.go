package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestInMemoryTestPoolResetsDatabaseAndStoreState(t *testing.T) {
	pool := NewInMemoryTestPool(OpenOptions{Audit: true})
	t.Cleanup(func() { _ = pool.Close() })

	// First acquire: dirty tables, seeded rows, triggers, PRAGMA, and Go caches.
	st1, err := pool.Acquire(bus.New())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st1.RegisterNode("pool-node-1", HashToken("tok-1"), "host-1"); err != nil {
		t.Fatal(err)
	}
	if err := st1.SetSetting(SettingKey("tests.pool"), `"dirty"`); err != nil {
		t.Fatal(err)
	}
	if err := st1.DB().Exec(`CREATE TRIGGER fail_events AFTER INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if err := st1.DB().Exec(`PRAGMA foreign_keys=ON`).Error; err != nil {
		t.Fatal(err)
	}
	// Mutate a trigger-guarded seeded table to prove trigger drop/recreate works.
	if err := st1.DB().Exec(`UPDATE maintenance_phase SET phase = 'freezing', revision = revision + 1`).Error; err != nil {
		t.Fatal(err)
	}
	if err := st1.Close(); err != nil {
		t.Fatal(err)
	}
	// Double Close must be safe.
	if err := st1.Close(); err != nil {
		t.Fatal(err)
	}

	// Second acquire reuses and resets the database; compare against a brand-new OpenWith.
	beforeFresh := time.Now().UTC()
	fresh, err := OpenWith(memdb.DSN(t, "fresh_ref"), bus.New(), OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fresh.Close() })
	afterFresh := time.Now().UTC()

	beforePool := time.Now().UTC()
	st2, err := pool.Acquire(bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st2.Close() })
	afterPool := time.Now().UTC()

	// Both databases must match schema, triggers, sequences, and every row.
	if err := compareEmptyStoreWithRealMigration(fresh.db, beforeFresh, afterFresh, st2.db, beforePool, afterPool); err != nil {
		t.Fatalf("reset pooled store diverged from fresh OpenWith: %v", err)
	}
	// Compare the reverse direction too so extra rows or triggers in st2 fail.
	if err := compareEmptyStoreWithRealMigration(st2.db, beforePool, afterPool, fresh.db, beforeFresh, afterFresh); err != nil {
		t.Fatalf("reset pooled store has extra objects/rows vs fresh OpenWith: %v", err)
	}

	// PRAGMA foreign_keys must be back to OFF (OpenWith default).
	var fk int
	if err := st2.DB().Raw(`PRAGMA foreign_keys`).Scan(&fk).Error; err != nil {
		t.Fatal(err)
	}
	if fk != 0 {
		t.Fatalf("PRAGMA foreign_keys = %d after reset, want 0", fk)
	}

	// Inserting an audit event must succeed (fail_events trigger was dropped).
	if _, _, _, err := st2.EnsureAdmin(SystemAudit(AuditSourceSeed, "tests.pool"), "admin", "gpuworks-test-password-2026"); err != nil {
		t.Fatalf("EnsureAdmin on reset store failed (trigger leaked?): %v", err)
	}
	// Template maintenance_phase trigger must still be enforced.
	if err := st2.DB().Exec(`DELETE FROM maintenance_phase`).Error; err == nil {
		t.Fatal("DELETE FROM maintenance_phase succeeded; template trigger missing after reset")
	}
}

func TestInMemoryTestPoolDiscardsSchemaMutatedDB(t *testing.T) {
	pool := NewInMemoryTestPool(OpenOptions{Audit: true})
	t.Cleanup(func() { _ = pool.Close() })

	st1, err := pool.Acquire(bus.New())
	if err != nil {
		t.Fatal(err)
	}
	if err := st1.DB().Exec(`CREATE TABLE tmp_schema_mutation (id INTEGER PRIMARY KEY)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := st1.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := pool.Acquire(bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st2.Close() })

	var n int64
	if err := st2.DB().Raw(`SELECT count(*) FROM sqlite_master WHERE name = 'tmp_schema_mutation'`).Scan(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("mutated schema table leaked into next acquired store")
	}
}

func TestInMemoryTestPoolConcurrentAcquireAndClose(t *testing.T) {
	pool := NewInMemoryTestPool(OpenOptions{Audit: true})
	t.Cleanup(func() { _ = pool.Close() })

	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 5 {
				st, err := pool.Acquire(bus.New())
				if err != nil {
					t.Errorf("worker %d iter %d acquire: %v", worker, i, err)
					return
				}
				if _, err := st.CreateTenant(context.Background(), SystemAudit(AuditSourceSeed, "tests.pool"),
					NewTenant{Slug: "t-conc", Name: "Concurrent"}, func() *TenantLimit { return nil }); err != nil {
					t.Errorf("worker %d iter %d create tenant: %v", worker, i, err)
				}
				if err := st.Close(); err != nil {
					t.Errorf("worker %d iter %d close: %v", worker, i, err)
				}
			}
		}(g)
	}
	wg.Wait()
}

type failingConnPool struct{ gorm.ConnPool }

func TestInMemoryTestPoolIsolatesGormDBCallbacksAndConnPool(t *testing.T) {
	pool := NewInMemoryTestPool(OpenOptions{Audit: true})
	t.Cleanup(func() { _ = pool.Close() })

	st1, err := pool.Acquire(bus.New())
	if err != nil {
		t.Fatal(err)
	}
	injected := errors.New("hostile callback injected")
	if err := st1.DB().Callback().Query().Before("gorm:query").Register("test:hostile", func(tx *gorm.DB) {
		_ = tx.AddError(injected)
	}); err != nil {
		t.Fatal(err)
	}
	// Confirm st1 sees the hostile callback.
	var probe int64
	if err := st1.DB().Table("tenants").Count(&probe).Error; !errors.Is(err, injected) {
		t.Fatalf("st1 error = %v, want %v", err, injected)
	}
	// Also swap Statement.ConnPool on st1.
	st1.DB().Statement.ConnPool = failingConnPool{}
	if err := st1.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := pool.Acquire(bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st2.Close() })
	if st1.DB() == st2.DB() {
		t.Fatal("pooled Acquire reused the same *gorm.DB instance")
	}
	if err := st2.DB().Table("tenants").Count(&probe).Error; err != nil || probe != 1 {
		t.Fatalf("st2 tenant count = %d, err = %v; hostile callback or ConnPool leaked", probe, err)
	}
	if _, err := st2.RegisterNode("clean-node", HashToken("tok"), "clean-host"); err != nil {
		t.Fatalf("st2 write failed after hostile st1: %v", err)
	}
}

func TestInMemoryTestPoolDiscardsTempObjectsAndAttachedDB(t *testing.T) {
	t.Run("temp_table_and_temp_trigger", func(t *testing.T) {
		pool := NewInMemoryTestPool(OpenOptions{Audit: true})
		t.Cleanup(func() { _ = pool.Close() })

		st1, err := pool.Acquire(bus.New())
		if err != nil {
			t.Fatal(err)
		}
		if err := st1.DB().Exec(`CREATE TEMP TABLE temp_leak (id INTEGER PRIMARY KEY)`).Error; err != nil {
			t.Fatal(err)
		}
		if err := st1.DB().Exec(`CREATE TEMP TRIGGER temp_fail_events AFTER INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'temp injected'); END`).Error; err != nil {
			t.Fatal(err)
		}
		if err := st1.Close(); err != nil {
			t.Fatal(err)
		}

		st2, err := pool.Acquire(bus.New())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st2.Close() })

		var tempCount int64
		if err := st2.DB().Raw(`SELECT count(*) FROM sqlite_temp_master`).Scan(&tempCount).Error; err != nil {
			t.Fatal(err)
		}
		if tempCount != 0 {
			t.Fatalf("sqlite_temp_master count = %d, want 0", tempCount)
		}
		if _, _, _, err := st2.EnsureAdmin(SystemAudit(AuditSourceSeed, "tests.pool"), "admin", "gpuworks-test-password-2026"); err != nil {
			t.Fatalf("EnsureAdmin failed (TEMP trigger leaked?): %v", err)
		}
	})

	t.Run("attached_database", func(t *testing.T) {
		pool := NewInMemoryTestPool(OpenOptions{Audit: true})
		t.Cleanup(func() { _ = pool.Close() })

		st1, err := pool.Acquire(bus.New())
		if err != nil {
			t.Fatal(err)
		}
		if err := st1.DB().Exec(`ATTACH DATABASE ':memory:' AS extra_leak`).Error; err != nil {
			t.Fatal(err)
		}
		if err := st1.Close(); err != nil {
			t.Fatal(err)
		}

		st2, err := pool.Acquire(bus.New())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st2.Close() })

		var dbs []struct {
			Seq        int
			Name, File string
		}
		if err := st2.DB().Raw(`PRAGMA database_list`).Scan(&dbs).Error; err != nil {
			t.Fatal(err)
		}
		for _, d := range dbs {
			if d.Name != "main" {
				t.Fatalf("attached schema %q leaked into st2", d.Name)
			}
		}
	})
}

func TestInMemoryTestPoolDiscardsMutatedSchemaMigrations(t *testing.T) {
	pool := NewInMemoryTestPool(OpenOptions{Audit: true})
	t.Cleanup(func() { _ = pool.Close() })

	st1, err := pool.Acquire(bus.New())
	if err != nil {
		t.Fatal(err)
	}
	var orig SchemaMigration
	if err := st1.DB().Order("version").First(&orig).Error; err != nil {
		t.Fatal(err)
	}
	if err := st1.DB().Exec(`UPDATE schema_migrations SET name = 'tampered_migration' WHERE version = ?`, orig.Version).Error; err != nil {
		t.Fatal(err)
	}
	if err := st1.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := pool.Acquire(bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st2.Close() })

	var got SchemaMigration
	if err := st2.DB().Where("version = ?", orig.Version).First(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.Name != orig.Name {
		t.Fatalf("schema_migrations[%d].name = %q, want %q", orig.Version, got.Name, orig.Name)
	}
}

func TestInMemoryTestPoolRejectsClosedAcquireAndResetsPragmas(t *testing.T) {
	pool := NewInMemoryTestPool(OpenOptions{Audit: true})

	st1, err := pool.Acquire(bus.New())
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`PRAGMA foreign_keys=ON`,
		`PRAGMA ignore_check_constraints=ON`,
		`PRAGMA recursive_triggers=ON`,
		`PRAGMA busy_timeout=123`,
	} {
		if err := st1.DB().Exec(stmt).Error; err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	seqBefore := inMemoryPoolSeq.Load()
	if err := st1.Close(); err != nil {
		t.Fatal(err)
	}

	for cycle := range 3 {
		st, err := pool.Acquire(bus.New())
		if err != nil {
			t.Fatalf("cycle %d acquire: %v", cycle, err)
		}
		// Verify the pooled connection was reused across multiple reset cycles
		// (including after sqlite_temp_master lazily attaches SQLite's temp schema).
		if gotSeq := inMemoryPoolSeq.Load(); gotSeq != seqBefore {
			t.Fatalf("cycle %d: inMemoryPoolSeq advanced from %d to %d: clean pooled DB was unexpectedly discarded", cycle, seqBefore, gotSeq)
		}
		if cycle == 0 {
			for pragma, want := range map[string]int{
				"foreign_keys":             0,
				"ignore_check_constraints": 0,
				"recursive_triggers":       0,
				"busy_timeout":             int(writerBusyTimeout.Milliseconds()),
			} {
				var got int
				if err := st.DB().Raw("PRAGMA " + pragma).Scan(&got).Error; err != nil {
					t.Fatalf("PRAGMA %s: %v", pragma, err)
				}
				if got != want {
					t.Fatalf("PRAGMA %s = %d after reset, want %d", pragma, got, want)
				}
			}
		}
		if err := st.Close(); err != nil {
			t.Fatalf("cycle %d close: %v", cycle, err)
		}
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Acquire(bus.New()); !errors.Is(err, errInMemoryTestPoolClosed) {
		t.Fatalf("Acquire after Close = %v, want %v", err, errInMemoryTestPoolClosed)
	}
}

func TestAllMigrationsRecordedFastPath(t *testing.T) {
	baseList := []migration{
		{Version: 1, Name: "init"},
		{Version: 325, Name: "cluster_admission_member_id_and_replacement"},
		{Version: 331, Name: "image_pd_ipc"},
		{Version: 333, Name: "retired_cache_dispositions"},
	}
	baseRecorded := []SchemaMigration{
		{Version: 1, Name: "init"},
		{Version: 325, Name: "cluster_admission_member_id_and_replacement"},
		{Version: 331, Name: "image_pd_ipc"},
		{Version: 333, Name: "retired_cache_dispositions"},
	}

	cases := []struct {
		name     string
		recorded []SchemaMigration
		list     []migration
		want     bool
	}{
		{
			name:     "exact_match",
			recorded: baseRecorded,
			list:     baseList,
			want:     true,
		},
		{
			name:     "missing_step",
			recorded: baseRecorded[:3],
			list:     baseList,
			want:     false,
		},
		{
			name: "renamed_legacy_step",
			recorded: []SchemaMigration{
				{Version: 1, Name: "legacy_init"},
				{Version: 325, Name: "cluster_admission_member_id_and_replacement"},
				{Version: 331, Name: "image_pd_ipc"},
				{Version: 333, Name: "retired_cache_dispositions"},
			},
			list: baseList,
			want: false,
		},
		{
			name: "pilot_marker_at_325",
			recorded: []SchemaMigration{
				{Version: 1, Name: "init"},
				{Version: 325, Name: communityCatalogMarker},
				{Version: 331, Name: "image_pd_ipc"},
				{Version: 333, Name: "retired_cache_dispositions"},
			},
			list: baseList,
			want: false,
		},
		{
			name: "pilot_marker_at_331",
			recorded: []SchemaMigration{
				{Version: 1, Name: "init"},
				{Version: 325, Name: "cluster_admission_member_id_and_replacement"},
				{Version: 331, Name: communityCatalogMarker},
				{Version: 333, Name: "retired_cache_dispositions"},
			},
			list: baseList,
			want: false,
		},
		{
			name: "pilot_marker_at_333",
			recorded: []SchemaMigration{
				{Version: 1, Name: "init"},
				{Version: 325, Name: "cluster_admission_member_id_and_replacement"},
				{Version: 331, Name: "image_pd_ipc"},
				{Version: 333, Name: communityCatalogMarker},
			},
			list: baseList,
			want: false,
		},
		{
			name: "community_marker_at_335_omitted_from_list",
			recorded: append(append([]SchemaMigration(nil), baseRecorded...),
				SchemaMigration{Version: 335, Name: communityCatalogMarker}),
			list: baseList,
			want: false,
		},
		{
			name: "extra_audit_marker_340_on_non_audit_build",
			recorded: append(append([]SchemaMigration(nil), baseRecorded...),
				SchemaMigration{Version: 340, Name: "audit_events"}),
			list: baseList,
			want: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := allMigrationsRecorded(tc.recorded, tc.list); got != tc.want {
				t.Fatalf("allMigrationsRecorded = %v, want %v", got, tc.want)
			}
		})
	}
}
