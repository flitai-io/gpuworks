package store

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestAPIKeyLifecycleMigration(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(sharedMemoryDSN(t, "key-lifecycle")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	if err := db.Exec("CREATE TABLE api_keys(id INTEGER PRIMARY KEY, user_id INTEGER, revoked_at DATETIME)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO api_keys VALUES (1,7,'2026-12-23 00:00:00'),(2,7,NULL)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	// An index occupies the table name but is not a table. SQLite refuses
	// the CREATE TABLE after the ALTER TABLE has already succeeded.
	if err := db.Exec("CREATE INDEX retired_api_key_prefixes ON api_keys(id)").Error; err != nil {
		t.Fatal(err)
	}
	lifecycleStep := migrationByName(t, "api_key_lifecycle")
	versionStep := migrationByName(t, "api_key_secret_version")
	err = applyMigration(db, lifecycleStep)
	if err == nil || !strings.Contains(err.Error(), "retired_api_key_prefixes") || db.Migrator().HasColumn("api_keys", "revoked_by_owner") {
		t.Fatalf("failed table creation did not roll back the column: %v", err)
	}
	if err := db.Exec("DROP INDEX retired_api_key_prefixes").Error; err != nil {
		t.Fatal(err)
	}
	for _, step := range []migration{lifecycleStep, versionStep} {
		version := step.Version
		// Abort the real marker insert after the DDL has run.
		if err := db.Exec("CREATE TRIGGER refuse_marker BEFORE INSERT ON schema_migrations BEGIN SELECT RAISE(ABORT, 'marker refused'); END").Error; err != nil {
			t.Fatal(err)
		}
		if err := applyMigration(db, step); err == nil || !strings.Contains(err.Error(), "marker refused") {
			t.Fatalf("migration %d did not reach the marker: %v", version, err)
		}
		check := func(applied bool) {
			t.Helper()
			var n int64
			if err := db.Model(&SchemaMigration{}).Where("version = ?", version).Count(&n).Error; err != nil || n > 1 || (n == 1) != applied {
				t.Fatalf("migration %d markers=%d err=%v", version, n, err)
			}
			lifecycle := version > lifecycleStep.Version || applied
			m := db.Migrator()
			if m.HasColumn("api_keys", "revoked_by_owner") != lifecycle || m.HasTable("retired_api_key_prefixes") != lifecycle ||
				m.HasColumn("api_keys", "secret_version") != (version == versionStep.Version && applied) {
				t.Fatalf("migration %d schema and marker disagree after applied=%v", version, applied)
			}
		}
		check(false)
		if err := db.Exec("DROP TRIGGER refuse_marker").Error; err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := migrateDB(db, []migration{step}); err != nil {
				t.Fatal(err)
			}
			check(true)
		}
		if err := step.Apply(db); err != nil {
			t.Fatal(err)
		}
	}
	var keys []APIKey
	if err := db.Order("id").Find(&keys).Error; err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 || keys[0].SecretVersion != 1 || keys[1].SecretVersion != 1 || keys[0].CanEnable(7, false) || !keys[0].CanEnable(1, true) || !keys[1].CanRotate(7) || !db.Migrator().HasTable(&RetiredAPIKeyPrefix{}) {
		t.Fatal("upgrade changed key state or gave the owner a new grant")
	}
}

func TestAPIKeyRotationAuditFollowsEachKeyAcrossPrefixes(t *testing.T) {
	s := newAuditStore(t)
	in := s.InTenant(DefaultTenantID)
	a := testAudit()
	u, err := in.CreateLocalUser(a, "key-owner", "", "gpuworks-test-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	a.ActorUserID = u.ID
	var prefixes [2]string
	var ids [2]uint
	for i := range prefixes {
		key, err := in.CreateAPIKey(a, "same-name", a.ActorUserID)
		if err != nil {
			t.Fatal(err)
		}
		prefixes[i] = auth.PrefixOf(key)
	}
	a.Action = auth.AuditAPIKeyRotate
	for step, i := range []int{0, 1, 0} {
		a.RequestID = fmt.Sprintf("rotate-%d", step)
		n := len(storedAudit(t, s))
		id, full, err := in.RotateAPIKey(a, prefixes[i])
		if err != nil {
			t.Fatal(err)
		}
		if step == 2 && id != ids[i] || step == 1 && id == ids[0] {
			t.Fatal("rotation crossed key identities")
		}
		ids[i] = id
		events := storedAudit(t, s)[n:]
		if len(events) != 2 {
			t.Fatalf("want both ends of the rotation, got %d events", len(events))
		}
		for j, prefix := range []string{prefixes[i], auth.PrefixOf(full)} {
			e := events[j]
			if e.ObjectID == nil || *e.ObjectID != prefix || e.RequestID == nil || *e.RequestID != a.RequestID ||
				e.Action != a.Action || e.Result != AuditResultOK || e.TenantID != a.Tenant {
				t.Fatalf("rotation %d lost the audit link at endpoint %d", step, j)
			}
		}
		prefixes[i] = auth.PrefixOf(full)
	}
}

func TestAPIKeyVersionChangesOnlyOnRotation(t *testing.T) {
	s := openUserIdentitiesStore(t)
	in := s.InTenant(DefaultTenantID)
	a := testAudit()
	a.ActorUserID = insertUser(t, s, "version-owner", "user", false).ID
	full, err := in.CreateAPIKey(a, "app", a.ActorUserID)
	if err != nil {
		t.Fatal(err)
	}
	for want := 1; want <= 3; want++ {
		prefix := auth.PrefixOf(full)
		if err := in.RenameAPIKey(a, prefix, fmt.Sprint(want)); err != nil {
			t.Fatal(err)
		}
		if err := in.RevokeAPIKey(a, prefix); err != nil {
			t.Fatal(err)
		}
		if _, _, err := in.RotateAPIKey(a, prefix); !errors.Is(err, ErrAPIKeyStateChanged) {
			t.Fatalf("rotate revoked key: %v", err)
		}
		keys, err := in.UserAPIKeys(a.ActorUserID)
		if err != nil || len(keys) != 1 || keys[0].RevokedAt == nil {
			t.Fatal("missing revoked key")
		}
		if err := in.EnableAPIKey(a, prefix, *keys[0].RevokedAt, false); err != nil {
			t.Fatal(err)
		}
		keys, err = in.UserAPIKeys(a.ActorUserID)
		if err != nil || len(keys) != 1 || keys[0].SecretVersion != uint(want) {
			t.Fatalf("expected credential version %d, err=%v", want, err)
		}
		if want < 3 {
			_, full, err = in.RotateAPIKey(a, prefix)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestAPIKeyRotationKeepsIdentityAndInvalidatesCachedCredentials(t *testing.T) {
	dsn := memdb.DSN(t, "rotation")
	open := func() *Store {
		s, err := Open(dsn, bus.New())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	s := open()
	if _, _, _, err := s.EnsureAdmin(testAudit(), "admin", "gpuworks-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	peer := open()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	peer.apiKeys.now = func() time.Time { return now }
	in := s.InTenant(DefaultTenantID)
	actor := testAudit()
	actor.ActorUserID = insertUser(t, s, "owner", "user", false).ID
	dep := scopeTestDeployment(t, s, "limited")
	if err := s.CreatePriorityClass(testAudit(), &PriorityClass{Name: "gold", Value: 30}); err != nil {
		t.Fatal(err)
	}
	old, err := in.CreateScopedAPIKey(actor, "original", actor.ActorUserID, APIKeyScope{Restricted: true, DeploymentIDs: []uint{dep}}, &APIKeyPriority{Class: "gold", Policy: "fixed"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := s.ResolveAPIKey(old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := peer.ResolveAPIKey(old); err != nil {
		t.Fatal(err)
	}
	initial, err := in.ListAPIKeys()
	if err != nil {
		t.Fatal(err)
	}
	id, next, err := in.RotateAPIKey(actor, before.Prefix)
	if err != nil {
		t.Fatal(err)
	}
	if id != before.KeyID || auth.PrefixOf(next) == before.Prefix {
		t.Fatal("rotation must preserve id and replace the prefix")
	}
	if _, err := s.ResolveAPIKey(old); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("old credential after commit: %v", err)
	}
	now = now.Add(apiKeyRecheckEvery)
	if _, err := peer.ResolveAPIKey(old); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("old credential on peer after recheck: %v", err)
	}
	rows, err := in.ListAPIKeys()
	if err != nil || len(rows) != 1 || !rows[0].CreatedAt.Equal(initial[0].CreatedAt) || !sameTime(rows[0].LastUsed, initial[0].LastUsed) {
		t.Fatalf("rotation changed usage metadata: %v", err)
	}
	current, err := s.ResolveAPIKey(next)
	if err != nil || current.KeyID != id || current.UserID != actor.ActorUserID || !current.Restricted || !current.Allows(dep) || current.Allows(dep+1) || current.Priority != before.Priority {
		t.Fatalf("identity changed: %v", err)
	}
	if err := in.RevokeAPIKey(actor, current.Prefix); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteDeployment(dep); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePriorityClass(testAudit(), "gold"); err != nil {
		t.Fatal(err)
	}
	revoked, err := in.ListAPIKeys()
	if err != nil {
		t.Fatal(err)
	}
	if err := in.EnableAPIKey(actor, current.Prefix, *revoked[0].RevokedAt, false); err != nil {
		t.Fatal(err)
	}
	enabled, err := s.ResolveAPIKey(next)
	if err != nil || !enabled.Restricted || len(enabled.Deployments) != 0 || enabled.Priority == current.Priority {
		t.Fatalf("restored obsolete grants: %v", err)
	}
	if _, err := s.ResolveAPIKey(old); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("retired value came back: %v", err)
	}
}

func TestAPIKeyRotationConflictsAndRetirement(t *testing.T) {
	s := openUserIdentitiesStore(t)
	in := s.InTenant(DefaultTenantID)
	a := testAudit()
	a.ActorUserID = insertUser(t, s, "owner", "user", false).ID
	old, err := in.CreateAPIKey(a, "app", a.ActorUserID)
	if err != nil {
		t.Fatal(err)
	}
	prefix := auth.PrefixOf(old)
	type result struct {
		secret string
		err    error
	}
	done := make(chan result, 2)
	for range 2 {
		go func() { _, secret, err := in.RotateAPIKey(a, prefix); done <- result{secret, err} }()
	}
	winner, loser := <-done, <-done
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, ErrNotFound) || loser.secret != "" {
		t.Fatalf("rotation race: %v / %v", winner.err, loser.err)
	}
	if _, err := s.ResolveAPIKey(winner.secret); err != nil {
		t.Fatal(err)
	}
	for _, taken := range []string{prefix, auth.PrefixOf(winner.secret)} {
		err := in.db().Transaction(func(tx *gorm.DB) error {
			return insertFreshAPIKey(in.mark(tx), &APIKey{TenantID: DefaultTenantID, Prefix: taken})
		})
		if !errors.Is(err, errAPIKeyPrefixTaken) {
			t.Fatalf("prefix reused: %v", err)
		}
	}
	keys, err := in.ListAPIKeys()
	if err != nil || len(keys) != 1 {
		t.Fatal("collision leaked a row")
	}
	calls := 0
	secret, err := issueAPIKey(func(string, string) error { calls++; return errAPIKeyPrefixTaken })
	if calls != 4 || secret != "" || !errors.Is(err, errAPIKeyPrefixTaken) {
		t.Fatal("collision retries unbounded or yielded a secret")
	}
}

func TestAPIKeyRotationUnknownCommit(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprint(committed), func(t *testing.T) {
			s := newAuditStore(t)
			in, u, _ := administeredAccount(t, s)
			actor := testAudit()
			actor.ActorUserID = u.ID
			old, err := in.CreateAPIKey(actor, "app", u.ID)
			if err != nil {
				t.Fatal(err)
			}
			before, err := s.ResolveAPIKey(old)
			if err != nil {
				t.Fatal(err)
			}
			failure, repair := failCommits(t, s, committed)
			id, secret, err := in.RotateAPIKey(actor, auth.PrefixOf(old))
			repair()
			if !errors.Is(err, failure) || secret != "" || id != 0 {
				t.Fatalf("uncertain rotation returned a credential or retried: %v", err)
			}
			if _, err := s.ResolveAPIKey(old); (committed && !errors.Is(err, ErrInvalidAPIKey)) || (!committed && err != nil) {
				t.Fatalf("stale cache: %v", err)
			}
			keys, err := in.UserAPIKeys(actor.ActorUserID)
			wantVersion := uint(1)
			if committed {
				wantVersion++
			}
			// administeredAccount supplied another key. Only the target can advance.
			if err != nil || len(keys) != 2 {
				t.Fatalf("expected both keys after uncertain commit, err=%v", err)
			}
			var target uint
			for _, key := range keys {
				if key.ID == before.KeyID {
					target = key.SecretVersion
				} else if key.SecretVersion != 1 {
					t.Fatal("unrelated key changed version")
				}
			}
			if target != wantVersion {
				t.Fatalf("version after uncertain commit=%d, want %d", target, wantVersion)
			}
			var n int64
			if err := s.db.Model(&RetiredAPIKeyPrefix{}).Count(&n).Error; err != nil || n > 1 || (n == 1) != committed {
				t.Fatalf("retirement count=%d: %v", n, err)
			}
		})
	}
}

func TestAPIKeyBulkRevocationWhenNoKeyIsActive(t *testing.T) {
	s := newAuditStore(t)
	in, u, _ := administeredAccount(t, s)
	owner := testAudit()
	owner.ActorUserID = u.ID
	owner.Tenant = u.TenantID
	admin := testAudit()
	admin.ActorUserID = u.ID + 1
	admin.Tenant = u.TenantID
	key := func() APIKey {
		t.Helper()
		keys, err := in.UserAPIKeys(u.ID)
		if err != nil || len(keys) != 1 {
			t.Fatalf("account keys: count=%d err=%v", len(keys), err)
		}
		return keys[0]
	}
	check := func(canRevoke bool) {
		t.Helper()
		views, err := in.AccountViews([]User{*u})
		if err != nil || len(views) != 1 || views[0].APIKeysActive != 0 || views[0].Actions.RevokeAPIKeys != canRevoke {
			t.Fatalf("want 0 active, revoke=%v, got %+v, err=%v", canRevoke, views, err)
		}
	}
	if err := in.RevokeAPIKey(owner, key().Prefix); err != nil {
		t.Fatal(err)
	}
	before := key()
	if !before.CanEnable(u.ID, false) {
		t.Fatal("owner must be able to undo a self-revocation")
	}
	check(true)
	sub := s.Bus.Subscribe(4, "apikey")
	defer sub.Close()
	events := len(storedAudit(t, s))
	for range 2 {
		if _, count, err := in.RevokeUserAPIKeys(admin, u.ID); err != nil || count != 0 {
			t.Fatalf("newly revoked=%d err=%v", count, err)
		}
		check(false)
		if len(storedAudit(t, s)) != events+1 {
			t.Fatal("only the change of recovery rights should be audited")
		}
	}
	if len(sub.C()) != 1 {
		t.Fatalf("want one event withdrawing owner recovery, got %d", len(sub.C()))
	}
	if ev := nextEvent(t, sub); ev.Key != before.Prefix || ev.Tenant != uint(u.TenantID) || ev.Reason != "revoked" {
		t.Fatalf("wrong recovery event: %+v", ev)
	}
	after := key()
	if after.RevokedAt == nil || !after.RevokedAt.Equal(*before.RevokedAt) || after.CanEnable(u.ID, false) {
		t.Fatal("administrator must retain the revocation time and withdraw owner recovery")
	}
	if err := in.EnableAPIKey(owner, before.Prefix, *before.RevokedAt, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale owner enable returned %v", err)
	}
}

func TestAPIKeyBulkRevocationOverridesSelfRevocation(t *testing.T) {
	s := openUserIdentitiesStore(t)
	in := s.InTenant(DefaultTenantID)
	a := testAudit()
	a.ActorUserID = insertUser(t, s, "owner", "user", false).ID
	for _, name := range []string{"self", "live"} {
		full, err := in.CreateAPIKey(a, name, a.ActorUserID)
		if err != nil {
			t.Fatal(err)
		}
		if name == "self" {
			if err := in.RevokeAPIKey(a, auth.PrefixOf(full)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, n, err := in.RevokeUserAPIKeys(testAudit(), a.ActorUserID); err != nil || n != 1 {
		t.Fatalf("bulk count=%d: %v", n, err)
	}
	keys, err := in.ListAPIKeys()
	if err != nil || len(keys) != 2 {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k.RevokedAt == nil || k.CanEnable(a.ActorUserID, false) {
			t.Fatal("bulk-revoked key remains under owner control")
		}
		if err := in.EnableAPIKey(a, k.Prefix, *k.RevokedAt, false); !errors.Is(err, ErrNotFound) {
			t.Fatal("owner undid administrator revoke")
		}
		if err := in.EnableAPIKey(testAudit(), k.Prefix, *k.RevokedAt, true); err != nil {
			t.Fatal(err)
		}
	}
}

// Both writes target one prefix. If revocation wins, rotation cannot mint
// anything. If rotation wins, a stale revoke cannot disable the successor.
func TestAPIKeyRotationRacesRevocation(t *testing.T) {
	s := openUserIdentitiesStore(t)
	in := s.InTenant(DefaultTenantID)
	a := testAudit()
	a.ActorUserID = insertUser(t, s, "owner", "user", false).ID
	full, err := in.CreateAPIKey(a, "app", a.ActorUserID)
	if err != nil {
		t.Fatal(err)
	}
	prefix := auth.PrefixOf(full)
	revoke := make(chan error, 1)
	go func() { revoke <- in.RevokeAPIKey(a, prefix) }()
	_, next, rotErr := in.RotateAPIKey(a, prefix)
	revokeErr := <-revoke
	switch {
	case revokeErr == nil:
		if !errors.Is(rotErr, ErrAPIKeyStateChanged) || next != "" {
			t.Fatalf("rotation survived revoke: %v", rotErr)
		}
	case errors.Is(revokeErr, ErrNotFound):
		if rotErr != nil {
			t.Fatal(rotErr)
		}
		if _, err := s.ResolveAPIKey(next); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal(revokeErr)
	}
	if _, err := s.ResolveAPIKey(full); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatal("old value still usable")
	}
}

func TestAPIKeyEnableLegacyRevocationTimes(t *testing.T) {
	s := newAuditStore(t)
	in, u, _ := administeredAccount(t, s)
	owner := testAudit()
	owner.ActorUserID, owner.Tenant = u.ID, u.TenantID
	admin := owner
	admin.ActorUserID++
	for _, tc := range []struct {
		stamp   string
		byOwner bool
	}{
		{"2026-12-23 00:00:00", false},
		{"2026-12-23T00:00:00.123456789Z", true},
	} {
		// SQLite retains the original text even when the driver reads it
		// as the same instant as the timestamp returned to the caller.
		res := s.DB().Exec("UPDATE api_keys SET revoked_at = ?, revoked_by_owner = ? WHERE tenant_id = ? AND user_id = ?", tc.stamp, tc.byOwner, u.TenantID, u.ID)
		if res.Error != nil || res.RowsAffected != 1 {
			t.Fatalf("seed legacy key: %v, rows=%d", res.Error, res.RowsAffected)
		}
		keys, err := in.UserAPIKeys(u.ID)
		if err != nil || len(keys) != 1 || keys[0].RevokedAt == nil {
			t.Fatalf("read revocation: %v", err)
		}
		k := keys[0]
		if err := in.EnableAPIKey(admin, k.Prefix, k.RevokedAt.Add(-time.Nanosecond), true); !errors.Is(err, ErrAPIKeyStateChanged) {
			t.Fatalf("stale timestamp: %v", err)
		}
		caller := owner
		if !tc.byOwner {
			if err := in.EnableAPIKey(owner, k.Prefix, *k.RevokedAt, false); !errors.Is(err, ErrNotFound) {
				t.Fatalf("owner of an administratively revoked key: %v", err)
			}
			caller = admin
		}
		if err := in.EnableAPIKey(caller, k.Prefix, *k.RevokedAt, !tc.byOwner); err != nil {
			t.Fatalf("enable %s: %v", tc.stamp, err)
		}
		keys, err = in.UserAPIKeys(u.ID)
		if err != nil || len(keys) != 1 || keys[0].RevokedAt != nil || keys[0].RevokedByOwner {
			t.Fatalf("revocation not cleared: %v", err)
		}
	}
}
