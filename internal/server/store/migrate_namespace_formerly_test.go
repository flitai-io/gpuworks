package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The three orders one module's steps were released in, as the license
// module's were: "shipped" recorded answers at 5 and left 3 and 4 free,
// "inserted" put hardware and mismatches at 3 and 4 below it, and
// "appended" keeps answers at 5 and moves the other two after it, naming
// the numbers "inserted" recorded them under. Only the numbers differ.
func formerlyStep(version int, name string, formerly int) Migration {
	m := createStep(version, name, "CREATE TABLE ee_quota_"+strings.ReplaceAll(name, " ", "_")+" (id INTEGER)")
	m.Formerly = formerly
	return m
}

func shippedSet() MigrationSet {
	return MigrationSet{Namespace: "quota", TablePrefix: "ee_quota_", Migrations: []Migration{
		formerlyStep(1, "items", 0), formerlyStep(2, "limits", 0), formerlyStep(5, "answers", 0),
	}}
}

func insertedSet() MigrationSet {
	return MigrationSet{Namespace: "quota", TablePrefix: "ee_quota_", Migrations: []Migration{
		formerlyStep(1, "items", 0), formerlyStep(2, "limits", 0),
		formerlyStep(3, "hardware", 0), formerlyStep(4, "mismatches", 0), formerlyStep(5, "answers", 0),
	}}
}

func appendedSet() MigrationSet {
	return MigrationSet{Namespace: "quota", TablePrefix: "ee_quota_", Migrations: []Migration{
		formerlyStep(1, "items", 0), formerlyStep(2, "limits", 0), formerlyStep(5, "answers", 0),
		formerlyStep(6, "hardware", 3), formerlyStep(7, "mismatches", 4),
	}}
}

// withoutFormer is set with every former number dropped: the executable
// that renumbered the steps without saying so.
func withoutFormer(set MigrationSet) MigrationSet {
	set.Migrations = append([]Migration(nil), set.Migrations...)
	for i := range set.Migrations {
		set.Migrations[i].Formerly = 0
	}
	return set
}

func versionsOf(rows []NamespaceMigration) []int {
	out := make([]int, len(rows))
	for i, r := range rows {
		out[i] = r.Version
	}
	return out
}

// fileMarkers reads the quota markers straight from the closed file, the
// way no open would change them.
func fileMarkers(t *testing.T, path string) []int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query("SELECT version FROM namespace_migrations WHERE namespace = 'quota' ORDER BY version")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Without Formerly, a database that recorded a step under a number the
// binary no longer has cannot start: the failure the declaration is for.
func TestARenumberedStepWithoutItsFormerNumberIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gpuworks.db")
	s := mustOpenWithSets(t, path, insertedSet())
	plain := withoutFormer(appendedSet())
	if _, err := reopen(t, s, path, plain); err == nil || !strings.Contains(err.Error(), "migration 3 (hardware) is recorded but this binary does not have it") {
		t.Fatalf("open with the step renumbered and no former number = %v", err)
	}
}

// A start rewrites the markers of renumbered steps, keeps their tables, runs
// nothing twice, and the next start finds nothing to do.
func TestAStartRenumbersTheMarkersOfRenumberedSteps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gpuworks.db")
	s := mustOpenWithSets(t, path, insertedSet())
	if got := versionsOf(markers(t, s, "quota")); !equalInts(got, []int{1, 2, 3, 4, 5}) {
		t.Fatalf("markers before = %v", got)
	}
	s, err := reopen(t, s, path, appendedSet())
	if err != nil {
		t.Fatalf("open with the steps renumbered: %v", err)
	}
	rows := markers(t, s, "quota")
	if got := versionsOf(rows); !equalInts(got, []int{1, 2, 5, 6, 7}) {
		t.Fatalf("markers after = %v; want 1 2 5 6 7", got)
	}
	for _, r := range rows {
		want := map[int]string{1: "items", 2: "limits", 5: "answers", 6: "hardware", 7: "mismatches"}[r.Version]
		if r.Name != want {
			t.Fatalf("marker %d is %q; want %q", r.Version, r.Name, want)
		}
	}
	for _, table := range []string{"ee_quota_hardware", "ee_quota_mismatches"} {
		if !tableExists(t, s, table) {
			t.Fatalf("%s was lost", table)
		}
	}
	if v, err := s.NamespaceVersion("quota"); err != nil || v != 7 {
		t.Fatalf("namespace version = %d, %v; want 7", v, err)
	}
	if s, err = reopen(t, s, path, appendedSet()); err != nil {
		t.Fatalf("second open: %v", err)
	}
	if got := versionsOf(markers(t, s, "quota")); !equalInts(got, []int{1, 2, 5, 6, 7}) {
		t.Fatalf("markers after the second open = %v", got)
	}
}

// A database that never had the step under its former number, and one that
// is already renumbered, start as before: the former number is only matched.
func TestAFormerNumberChangesNothingForOtherDatabases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gpuworks.db")
	s := mustOpenWithSets(t, path, shippedSet())
	s, err := reopen(t, s, path, appendedSet())
	if err != nil {
		t.Fatalf("open a database at the shipped order: %v", err)
	}
	if got := versionsOf(markers(t, s, "quota")); !equalInts(got, []int{1, 2, 5, 6, 7}) {
		t.Fatalf("markers = %v; want the two later steps applied as 6 and 7", got)
	}
	fresh := mustOpenWithSets(t, filepath.Join(t.TempDir(), "gpuworks.db"), appendedSet())
	if got := versionsOf(markers(t, fresh, "quota")); !equalInts(got, []int{1, 2, 5, 6, 7}) {
		t.Fatalf("fresh markers = %v", got)
	}
}

// A marker at a former number under another name is not the step: it stays
// a step the binary does not have, and the refused start renumbers nothing.
func TestAFormerNumberMatchesOnlyUnderTheStepsName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gpuworks.db")
	other := insertedSet()
	other.Migrations[3] = formerlyStep(4, "other mismatches", 0)
	s := mustOpenWithSets(t, path, other)
	if _, err := reopen(t, s, path, appendedSet()); err == nil || !strings.Contains(err.Error(), "migration 4 (other mismatches) is recorded but this binary does not have it") {
		t.Fatalf("open where the former number names another step = %v", err)
	}
	if got := fileMarkers(t, path); !equalInts(got, []int{1, 2, 3, 4, 5}) {
		t.Fatalf("a refused open changed the markers: %v", got)
	}
}

// A database holding a step under both its numbers is refused and left as
// it is.
func TestAStepRecordedUnderBothNumbersIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gpuworks.db")
	s := mustOpenWithSets(t, path, insertedSet())
	if err := s.db.Create(&NamespaceMigration{Namespace: "quota", Version: 6, Name: "hardware"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := reopen(t, s, path, appendedSet()); err == nil || !strings.Contains(err.Error(), "recorded both as 6 and as its former number 3") {
		t.Fatalf("open with both numbers recorded = %v", err)
	}
	if got := fileMarkers(t, path); !equalInts(got, []int{1, 2, 3, 4, 5, 6}) {
		t.Fatalf("a refused open changed the markers: %v", got)
	}
}

func TestMalformedFormerNumbersAreRefusedBeforeTheDatabaseIsTouched(t *testing.T) {
	cases := map[string]struct {
		steps []Migration
		want  string
	}{
		"negative":       {[]Migration{formerlyStep(1, "items", -1)}, "has former number -1"},
		"current number": {[]Migration{formerlyStep(1, "items", 0), formerlyStep(2, "limits", 1)}, "was formerly 1, which is another step's number now"},
		"twice":          {[]Migration{formerlyStep(1, "items", 0), formerlyStep(4, "limits", 2), formerlyStep(5, "answers", 2)}, "former number 2 is given twice"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "gpuworks.db")
			set := MigrationSet{Namespace: "quota", TablePrefix: "ee_quota_", Migrations: c.steps}
			if _, err := openWithSets(t, path, set); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("open = %v; want %q", err, c.want)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the database file was touched: %v", err)
			}
		})
	}
}

// A rewrite that fails part way leaves every marker where it was: the second
// marker refused (a trigger aborting its update) or left unchanged (a
// trigger ignoring it) rolls the first one back too, and the start fails.
func TestAFailedRenumberingLeavesEveryMarkerWhereItWas(t *testing.T) {
	for name, raise := range map[string]string{
		"refused":   "RAISE(ABORT, 'injected failure')",
		"unchanged": "RAISE(IGNORE)",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "gpuworks.db")
			s := mustOpenWithSets(t, path, insertedSet())
			if err := s.db.Exec("CREATE TRIGGER fail_second_renumber BEFORE UPDATE OF version ON namespace_migrations WHEN OLD.version = 4 BEGIN SELECT " + raise + "; END").Error; err != nil {
				t.Fatal(err)
			}
			_, err := reopen(t, s, path, appendedSet())
			if err == nil || !strings.Contains(err.Error(), "renumber migration 4 to 7") {
				t.Fatalf("open with the second renumbering failing = %v", err)
			}
			if got := fileMarkers(t, path); !equalInts(got, []int{1, 2, 3, 4, 5}) {
				t.Fatalf("markers after the failed rewrite = %v; want 1 2 3 4 5", got)
			}
		})
	}
}

// A database holding a step under both numbers is refused by the member's
// adoption check too, and nothing is written.
func TestAdoptionRefusesAStepRecordedUnderBothNumbers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gpuworks.db")
	st := mustOpenWithSets(t, path, insertedSet())
	if err := st.db.Create(&NamespaceMigration{Namespace: "quota", Version: 6, Name: "hardware"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.AdoptExtensionSchemas(context.Background(), []MigrationSet{appendedSet()}); err == nil || !strings.Contains(err.Error(), "recorded both as 6 and as its former number 3") {
		t.Fatalf("adopt with both numbers recorded = %v", err)
	}
	if got := versionsOf(markers(t, st, "quota")); !equalInts(got, []int{1, 2, 3, 4, 5, 6}) {
		t.Fatalf("adoption changed the markers: %v", got)
	}
}

// The read-only checks renumber in memory and write nothing: the cluster
// upgrade finds no step pending for a database at the earlier order, and a
// member adopts its schemas.
func TestReadOnlyChecksRenumberWithoutWriting(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "gpuworks.db")
	st := mustOpenWithSets(t, path, insertedSet())
	admitUpgradeMembers(t, st)

	status, err := st.ClusterUpgradeFor([]MigrationSet{appendedSet()}).Status(ctx)
	if err != nil {
		t.Fatalf("status of an executable with the steps renumbered: %v", err)
	}
	if status.Pending() != 0 || status.AppliedExtensions != 5 || status.KnownExtensions != 5 {
		t.Fatalf("status = pending %d, applied %d of %d; want nothing pending", status.Pending(), status.AppliedExtensions, status.KnownExtensions)
	}
	if err := st.AdoptExtensionSchemas(ctx, []MigrationSet{appendedSet()}); err != nil {
		t.Fatalf("adopt with the steps renumbered: %v", err)
	}
	if got := versionsOf(markers(t, st, "quota")); !equalInts(got, []int{1, 2, 3, 4, 5}) {
		t.Fatalf("a read-only check changed the markers: %v", got)
	}

	// The plain executable, without the former numbers, is refused by both.
	plain := withoutFormer(appendedSet())
	if _, err := st.ClusterUpgradeFor([]MigrationSet{plain}).Status(ctx); !errors.Is(err, ErrSchemaIncompatible) {
		t.Fatalf("status without the former numbers: %v; want ErrSchemaIncompatible", err)
	}
	if err := st.AdoptExtensionSchemas(ctx, []MigrationSet{plain}); err == nil {
		t.Fatal("adopt without the former numbers succeeded")
	}

	// Both numbers recorded: the cluster check refuses too.
	if err := st.db.Create(&NamespaceMigration{Namespace: "quota", Version: 6, Name: "hardware"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClusterUpgradeFor([]MigrationSet{appendedSet()}).Status(ctx); !errors.Is(err, ErrSchemaIncompatible) {
		t.Fatalf("status with both numbers recorded: %v; want ErrSchemaIncompatible", err)
	}
}

// The upgrade window's migrate step rewrites the markers on the database it
// migrates, alongside a new step.
func TestUpgradeWindowRenumbersMarkersWhenItMigrates(t *testing.T) {
	ctx := context.Background()
	st := mustOpenWithSets(t, filepath.Join(t.TempDir(), "gpuworks.db"), insertedSet())
	keys := admitUpgradeMembers(t, st)
	grown := appendedSet()
	grown.Migrations = append(grown.Migrations, formerlyStep(8, "quotas", 0))
	next := st.ClusterUpgradeFor([]MigrationSet{grown})
	status, err := next.Status(ctx)
	if err != nil || status.Pending() != 1 {
		t.Fatalf("status = pending %d, %v; want the one new step", status.Pending(), err)
	}
	for _, key := range keys {
		if err := next.Report(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := next.Begin(ctx); err != nil {
		t.Fatal(err)
	}
	if status, err = next.Migrate(ctx); err != nil || status.Pending() != 0 {
		t.Fatalf("migrate = pending %d, %v", status.Pending(), err)
	}
	if got := versionsOf(markers(t, st, "quota")); !equalInts(got, []int{1, 2, 5, 6, 7, 8}) {
		t.Fatalf("markers after migrate = %v; want 1 2 5 6 7 8", got)
	}
	if _, err := next.Finish(ctx); err != nil {
		t.Fatal(err)
	}
}
