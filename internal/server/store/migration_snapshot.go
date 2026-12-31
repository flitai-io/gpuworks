package store

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// schemaRecords is what the migration chain leaves on an empty database, as SQL.
// An in-memory database is always opened empty, and replaying the whole
// migration chain on it costs a few hundred milliseconds — paid by every test
// that opens a store, hundreds of times per package. The chain is
// deterministic on an empty database, so the first such open in a process
// runs it for real on a private template and records the result as SQL; later
// empty in-memory opens replay that record instead. The metering anchor is the
// one seed that depends on the time the chain ran, so the replay re-stamps it
// (restampMeteringAnchor). A database that already holds tables always takes
// the real migration path, so upgrade behaviour is never served from the
// record, and so does a server's empty file database; a test process opens
// those from the record too (replayEmptyFiles).
//
// A build that keeps audit events can have steps another build leaves out, so
// the two never share a record.
type schemaRecords struct {
	list          func(audit bool) []migration
	without, with schemaRecord
}

type schemaRecord struct {
	once   sync.Once
	stmts  []string
	script string
	err    error
}

var migratedSchemas = schemaRecords{list: coreMigrations}

// statements returns the record of the builds with or without audit events,
// made on its first use.
func (r *schemaRecords) statements(audit bool) ([]string, error) {
	record := r.load(audit)
	return record.stmts, record.err
}

// script returns the statements of the builds with or without audit events
// joined into one multi-statement SQL script, made on its first use.
func (r *schemaRecords) script(audit bool) (string, error) {
	record := r.load(audit)
	return record.script, record.err
}

func (r *schemaRecords) load(audit bool) *schemaRecord {
	record := &r.without
	if audit {
		record = &r.with
	}
	record.once.Do(func() {
		record.stmts, record.err = recordMigratedSchema(r.list(audit))
		if record.err == nil {
			record.script = joinSchemaStatements(record.stmts)
		}
	})
	return record
}

// migrateFromRecord brings a database up to the current schema, from the
// record when it is empty.
func (s *Store) migrateFromRecord() error {
	empty, err := databaseIsEmpty(s.db)
	if err != nil {
		return err
	}
	if !empty {
		return s.migrate()
	}
	script, err := migratedSchemas.script(s.keepsAudit())
	if err != nil {
		return err
	}
	// The replay is the migrations' result: like them, it runs before the
	// tenant check of ADR 0094 decision 5 applies.
	return uncheckedDB(s.db).Transaction(func(tx *gorm.DB) error {
		return replayMigratedScript(tx, script, time.Now().UTC())
	})
}

// replayMigratedSchema runs the record on an empty database as if the chain
// ran at now.
func replayMigratedSchema(tx *gorm.DB, stmts []string, now time.Time) error {
	return replayMigratedScript(tx, joinSchemaStatements(stmts), now)
}

// replayMigratedScript executes a pre-joined schema script in one roundtrip
// and re-stamps the time-dependent metering anchor.
func replayMigratedScript(tx *gorm.DB, script string, now time.Time) error {
	if script != "" {
		if err := tx.Exec(script).Error; err != nil {
			return fmt.Errorf("replay migrated schema: %w", err)
		}
	}
	// The one time-dependent seed in the chain: re-stamp it as of now.
	if err := restampMeteringAnchor(tx, now); err != nil {
		return fmt.Errorf("replay migrated schema: %w", err)
	}
	return nil
}

// terminateSQLStatement writes stmt followed by a semicolon. When the last
// line contains a "--" comment it inserts a newline before ";" so the comment
// cannot swallow the terminator; otherwise it appends ";\n" directly so SQLite
// records DDL in sqlite_master without a spurious trailing newline.
func terminateSQLStatement(b *strings.Builder, stmt string) {
	b.WriteString(stmt)
	lastLine := stmt
	if nl := strings.LastIndexByte(stmt, '\n'); nl >= 0 {
		lastLine = stmt[nl+1:]
	}
	if strings.Contains(lastLine, "--") {
		b.WriteString("\n;\n")
	} else {
		b.WriteString(";\n")
	}
}

// joinSchemaStatements combines statements into a single SQLite script,
// coalescing consecutive single-row INSERT statements that share the same
// target table and column list into bounded multi-row INSERTs.
func joinSchemaStatements(stmts []string) string {
	const maxCoalescedInsertRows = 200
	var b strings.Builder
	var pendingPrefix string
	pendingRows := 0
	flushInsert := func() {
		if pendingPrefix != "" {
			b.WriteString(";\n")
			pendingPrefix = ""
			pendingRows = 0
		}
	}
	for _, stmt := range stmts {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		if strings.HasPrefix(stmt, "INSERT INTO ") && strings.HasSuffix(stmt, ")") {
			if prefix, values, ok := strings.Cut(stmt, ") VALUES ("); ok && !strings.Contains(prefix, "\n") && !strings.Contains(prefix, "--") {
				insertPrefix := prefix + ") VALUES "
				rowTuple := "(" + values
				if insertPrefix == pendingPrefix && pendingRows < maxCoalescedInsertRows {
					b.WriteString(",\n")
					b.WriteString(rowTuple)
					pendingRows++
					continue
				}
				flushInsert()
				pendingPrefix = insertPrefix
				pendingRows = 1
				b.WriteString(insertPrefix)
				b.WriteString(rowTuple)
				continue
			}
		}
		flushInsert()
		terminateSQLStatement(&b, stmt)
	}
	flushInsert()
	return b.String()
}

// recordMigratedSchema runs migrationList on a fresh private in-memory
// database and returns the statements that recreate the result: every table,
// then its rows (the migration markers and any seeded data, including
// AUTOINCREMENT counters), then indexes, views and triggers.
func recordMigratedSchema(migrationList []migration) ([]string, error) {
	const dsn = "file:gpuworks-migrated-schema?mode=memory&cache=shared"
	gdb, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger:  logger.Default.LogMode(logger.Silent),
		NowFunc: func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		return nil, fmt.Errorf("open migration template: %w", err)
	}
	pool, err := gdb.DB()
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if err := migrateDB(gdb, migrationList); err != nil {
		return nil, err
	}
	return dumpDatabase(gdb)
}

type schemaObject struct {
	Type string
	Name string
	SQL  string
}

func dumpDatabase(db *gorm.DB) ([]string, error) {
	var objects []schemaObject
	if err := db.Raw(`SELECT type, name, sql FROM sqlite_master
		WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite_%'
		ORDER BY CASE type WHEN 'table' THEN 0 WHEN 'index' THEN 1 WHEN 'view' THEN 2 ELSE 3 END, rowid`).
		Scan(&objects).Error; err != nil {
		return nil, fmt.Errorf("read schema: %w", err)
	}
	var tables, rest []string
	var tableNames []string
	for _, o := range objects {
		if o.Type == "table" {
			tables = append(tables, o.SQL)
			tableNames = append(tableNames, o.Name)
		} else {
			rest = append(rest, o.SQL)
		}
	}
	var hasSequence int64
	if err := db.Raw(`SELECT count(*) FROM sqlite_master WHERE name = 'sqlite_sequence'`).Scan(&hasSequence).Error; err != nil {
		return nil, err
	}
	if hasSequence > 0 {
		tableNames = append(tableNames, "sqlite_sequence")
	}
	stmts := tables
	for _, table := range tableNames {
		rows, err := dumpRows(db, table)
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, rows...)
	}
	return append(stmts, rest...), nil
}

// dumpRows renders every row of table as an INSERT, letting SQLite's quote()
// produce the literals so each value keeps its exact storage class.
func dumpRows(db *gorm.DB, table string) ([]string, error) {
	// The schema record is the migrations' result and reads every row of
	// every table, so it is outside the tenant check (ADR 0094 decision 5).
	db = uncheckedDB(db)
	var columns []string
	if err := db.Raw(`SELECT name FROM pragma_table_info(?) ORDER BY cid`, table).Scan(&columns).Error; err != nil {
		return nil, fmt.Errorf("read columns of %s: %w", table, err)
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("read columns of %s: none", table)
	}
	quoted := make([]string, len(columns))
	values := make([]string, len(columns))
	for i, c := range columns {
		quoted[i] = quoteIdent(c)
		values[i] = "quote(" + quoteIdent(c) + ")"
	}
	prefix := "INSERT INTO " + quoteIdent(table) + " (" + strings.Join(quoted, ", ") + ") VALUES ("
	var rows []string
	if err := db.Raw(`SELECT ? || `+strings.Join(values, ` || ', ' || `)+` || ')' FROM `+quoteIdent(table)+` ORDER BY rowid`, prefix).
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("read rows of %s: %w", table, err)
	}
	return rows, nil
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func databaseIsEmpty(db *gorm.DB) (bool, error) {
	var n int64
	if err := db.Raw(`SELECT count(*) FROM sqlite_master WHERE name NOT LIKE 'sqlite_%'`).Scan(&n).Error; err != nil {
		return false, fmt.Errorf("inspect database: %w", err)
	}
	return n == 0, nil
}
