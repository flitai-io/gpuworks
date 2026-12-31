package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"gorm.io/gorm"
)

// countingPool counts the statements an import sends and the largest number of
// values one carries.
type countingPool struct {
	gorm.ConnPool
	statements, values int
}

func (p *countingPool) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	p.statements++
	p.values = max(p.values, len(args))
	return p.ConnPool.ExecContext(ctx, query, args...)
}

// The rows of a table are written many to a statement. Every value arrives
// with its type and its bytes, whichever row of a statement it is in, and a
// statement stays within its bounds.
//
//	go test ./internal/server/store -run TestAnImportWritesRowsInBatches
func TestAnImportWritesRowsInBatches(t *testing.T) {
	dir := t.TempDir()
	columns := []string{"id", "a", "b", "odd ? \"name"}
	ddl := `CREATE TABLE t(id INTEGER PRIMARY KEY, a, b, "odd ? ""name" DATETIME)`
	open := func(name string) *gorm.DB {
		g := openTestSQLiteFile(t, filepath.Join(dir, name), &gorm.Config{})
		if err := g.Exec(ddl).Error; err != nil {
			t.Fatal(err)
		}
		return g
	}
	source, target := open("source.db"), open("target.db")
	from, err := source.DB()
	if err != nil {
		t.Fatal(err)
	}
	// 1003 rows of every kind of value, then rows large enough to end a
	// statement on their size.
	if _, err := from.Exec(`WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c WHERE x < 1003)
		INSERT INTO t SELECT x,
			CASE x % 7 WHEN 0 THEN NULL WHEN 1 THEN '' WHEN 2 THEN x'' WHEN 3 THEN CAST(x'610062' AS TEXT) WHEN 4 THEN x'00ff' WHEN 5 THEN x * 1.5 ELSE x END,
			CASE x % 3 WHEN 0 THEN 'text' || x WHEN 1 THEN NULL ELSE -x END,
			'2026-12-31 04:05:06.789+08:00' FROM c`); err != nil {
		t.Fatal(err)
	}
	if _, err := from.Exec(`WITH RECURSIVE c(x) AS (SELECT 2001 UNION ALL SELECT x+1 FROM c WHERE x < 2005)
		INSERT INTO t SELECT x, zeroblob(700000), 'after', NULL FROM c`); err != nil {
		t.Fatal(err)
	}

	pool := &countingPool{}
	if err := target.Transaction(func(tx *gorm.DB) error {
		pool.ConnPool = tx.Statement.ConnPool
		tx.Statement.ConnPool = pool
		defer func() { tx.Statement.ConnPool = pool.ConnPool }()
		return copySQLiteImportTable(t.Context(), from, tx, sqliteImportTable{name: "t", columns: columns})
	}); err != nil {
		t.Fatal(err)
	}
	// 60 rows of four values fill a statement: 16 full ones, one whose size
	// ends it after two large rows, one more of two, and the last row.
	if pool.statements != 19 || pool.values != sqliteImportBatchValues {
		t.Errorf("%d statements of at most %d values", pool.statements, pool.values)
	}

	dump := func(g *gorm.DB) []string {
		db, err := g.DB()
		if err != nil {
			t.Fatal(err)
		}
		rows, err := db.Query(`SELECT id, typeof(a), hex(a), typeof(b), hex(b), typeof("odd ? ""name"), hex("odd ? ""name") FROM t ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var all []string
		for rows.Next() {
			var id int
			var v [6]string
			if err := rows.Scan(&id, &v[0], &v[1], &v[2], &v[3], &v[4], &v[5]); err != nil {
				t.Fatal(err)
			}
			all = append(all, fmt.Sprint(id, v))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return all
	}
	want, got := dump(source), dump(target)
	if len(want) != 1008 || len(got) != len(want) {
		t.Fatalf("%d rows were copied of %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("row %d is %.200s, want %.200s", i, got[i], want[i])
		}
	}
}
