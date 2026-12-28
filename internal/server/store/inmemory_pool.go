package store

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/bus"
)

var (
	inMemoryPoolSeq           atomic.Uint64
	errPoolSchemaChanged      = errors.New("pooled in-memory schema changed")
	errInMemoryTestPoolClosed = errors.New("in-memory test pool is closed")
)

// InMemoryTestPool hands out isolated, freshly reset in-memory stores backed by
// warm SQLite connections whose schema is already loaded. Each acquired Store
// has its own fresh Bus and storeState (caches, audit counters, secretbox) and
// database contents identical to OpenWith on an empty in-memory database.
type InMemoryTestPool struct {
	opts OpenOptions

	initOnce sync.Once
	initErr  error
	snap     *resetSnapshot

	mu     sync.Mutex
	idle   []*pooledDB
	closed bool
}

type pooledDB struct {
	gdb        *gorm.DB
	sqlDB      *sql.DB
	dirty      bool
	dirtyStmts []*sql.Stmt
}

type migrationMarker struct {
	version int
	name    string
}

type resetSnapshot struct {
	objects           map[string]string   // "type:name" -> sql (non-trigger)
	triggers          map[string]string   // trigger name -> sql
	triggerOrder      []string            // sorted trigger names
	triggerTables     map[string][]string // table name -> trigger names
	emptyTables       []string            // sorted tables with 0 rows after OpenWith
	dirtyCheckQueries []string            // chunked UNION ALL EXISTS queries over emptyTables
	seededTables      []seededTable       // non-empty tables after OpenWith (excluding schema_migrations)
	hasSequence       bool
	sequenceScript    string
	migrations        []migrationMarker
}

type seededTable struct {
	name        string
	rows        []string
	insertSQL   string
	hasTriggers bool
}

// NewInMemoryTestPool returns a pool that hands out clean in-memory stores
// configured with o. Only standard in-memory options (no extensions or custom
// external AuditStorage) are supported.
func NewInMemoryTestPool(o OpenOptions) *InMemoryTestPool {
	return &InMemoryTestPool{opts: o}
}

// Acquire returns a fresh Store with an empty-equivalent database and clean
// in-memory state. Calling Close on the returned Store releases its state and
// returns the underlying SQLite connection to the pool.
func (p *InMemoryTestPool) Acquire(b *bus.Bus) (*Store, error) {
	if len(p.opts.Extensions) > 0 || p.opts.AuditStorage != nil {
		return nil, errors.New("in-memory test pool does not support extensions or custom audit storage")
	}
	if p.isClosed() {
		return nil, errInMemoryTestPoolClosed
	}
	p.initOnce.Do(func() {
		p.initErr = p.initSnapshot()
	})
	if p.initErr != nil {
		return nil, p.initErr
	}

	entry, closed := p.popIdle()
	if closed {
		return nil, errInMemoryTestPoolClosed
	}
	if entry != nil && entry.dirty {
		if err := p.reset(entry); err != nil {
			_ = entry.close()
			entry = nil
		}
	}
	if entry == nil {
		var err error
		entry, err = p.openFresh()
		if err != nil {
			return nil, err
		}
		if p.isClosed() {
			_ = entry.close()
			return nil, errInMemoryTestPoolClosed
		}
	}
	entry.dirty = true
	st, err := p.wrapEntry(entry, b)
	if err != nil {
		_ = entry.close()
		return nil, err
	}
	return st, nil
}

// Close closes every idle SQLite connection held by the pool. Any store still
// checked out closes its connection when that store's Close runs.
func (p *InMemoryTestPool) Close() error {
	p.mu.Lock()
	p.closed = true
	idle := p.idle
	p.idle = nil
	p.mu.Unlock()

	var errs error
	for _, entry := range idle {
		errs = errors.Join(errs, entry.close())
	}
	return errs
}

func (e *pooledDB) close() error {
	var errs error
	for _, stmt := range e.dirtyStmts {
		errs = errors.Join(errs, stmt.Close())
	}
	e.dirtyStmts = nil
	if e.sqlDB != nil {
		errs = errors.Join(errs, e.sqlDB.Close())
	}
	return errs
}

func (e *pooledDB) ensureDirtyStmts(queries []string) error {
	if len(e.dirtyStmts) == len(queries) {
		return nil
	}
	stmts := make([]*sql.Stmt, 0, len(queries))
	for _, q := range queries {
		stmt, err := e.sqlDB.Prepare(q)
		if err != nil {
			for _, s := range stmts {
				_ = s.Close()
			}
			return err
		}
		stmts = append(stmts, stmt)
	}
	e.dirtyStmts = stmts
	return nil
}

func (p *InMemoryTestPool) initSnapshot() error {
	entry, err := p.openFresh()
	if err != nil {
		return err
	}
	snap, err := captureResetSnapshot(entry.gdb)
	if err != nil {
		_ = entry.sqlDB.Close()
		return err
	}
	p.snap = snap
	return p.pushIdle(entry)
}

func (p *InMemoryTestPool) openFresh() (*pooledDB, error) {
	dsn := fmt.Sprintf("file:gpuworks_pool_%d?mode=memory&cache=shared", inMemoryPoolSeq.Add(1))
	var sqlDB *sql.DB
	opts := p.opts
	opts.captureSQLDB = &sqlDB
	st, err := OpenWith(dsn, bus.New(), opts)
	if err != nil {
		return nil, err
	}
	if sqlDB == nil {
		_ = st.Close()
		return nil, errors.New("in-memory store did not expose sql.DB")
	}
	// Release the initial storeState's resources without closing sqlDB.
	st.audit.close()
	st.platformTokens.close()
	st.writerGuard.reportStop()
	return &pooledDB{gdb: st.db, sqlDB: sqlDB}, nil
}

func (p *InMemoryTestPool) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func (p *InMemoryTestPool) popIdle() (*pooledDB, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, true
	}
	if len(p.idle) == 0 {
		return nil, false
	}
	n := len(p.idle) - 1
	entry := p.idle[n]
	p.idle[n] = nil
	p.idle = p.idle[:n]
	return entry, false
}

func (p *InMemoryTestPool) pushIdle(entry *pooledDB) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return entry.close()
	}
	p.idle = append(p.idle, entry)
	p.mu.Unlock()
	return nil
}

func (p *InMemoryTestPool) wrapEntry(entry *pooledDB, b *bus.Bus) (*Store, error) {
	var once sync.Once
	var returnErr error
	opts := p.opts
	opts.poolEntry = entry
	opts.poolReturn = func() error {
		once.Do(func() {
			returnErr = p.pushIdle(entry)
		})
		return returnErr
	}
	return OpenWith("", b, opts)
}

type masterEntry struct {
	Type    string
	Name    string
	TblName string `gorm:"column:tbl_name"`
	SQL     string
}

func captureResetSnapshot(gdb *gorm.DB) (*resetSnapshot, error) {
	db := uncheckedDB(gdb)
	var entries []masterEntry
	if err := db.Raw(`SELECT type, name, tbl_name, COALESCE(sql, '') AS sql FROM sqlite_master WHERE name NOT LIKE 'sqlite_%'`).
		Scan(&entries).Error; err != nil {
		return nil, fmt.Errorf("inspect sqlite_master: %w", err)
	}
	snap := &resetSnapshot{
		objects:       make(map[string]string, len(entries)),
		triggers:      map[string]string{},
		triggerTables: map[string][]string{},
	}
	var tableNames []string
	for _, e := range entries {
		if e.Type == "trigger" {
			snap.triggers[e.Name] = e.SQL
			snap.triggerOrder = append(snap.triggerOrder, e.Name)
			snap.triggerTables[e.TblName] = append(snap.triggerTables[e.TblName], e.Name)
			continue
		}
		snap.objects[e.Type+":"+e.Name] = e.SQL
		if e.Type == "table" {
			tableNames = append(tableNames, e.Name)
		}
	}
	sort.Strings(snap.triggerOrder)
	sort.Strings(tableNames)

	var migRows []SchemaMigration
	if err := db.Select("version", "name").Order("version, name").Find(&migRows).Error; err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	snap.migrations = make([]migrationMarker, len(migRows))
	for i, r := range migRows {
		snap.migrations[i] = migrationMarker{version: r.Version, name: r.Name}
	}
	for _, tbl := range tableNames {
		if tbl == "schema_migrations" {
			continue
		}
		rows, err := dumpRows(gdb, tbl)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			snap.emptyTables = append(snap.emptyTables, tbl)
			continue
		}
		snap.seededTables = append(snap.seededTables, seededTable{
			name:        tbl,
			rows:        rows,
			insertSQL:   joinSchemaStatements(rows),
			hasTriggers: len(snap.triggerTables[tbl]) > 0,
		})
	}
	var hasSeq int64
	if err := db.Raw(`SELECT count(*) FROM sqlite_master WHERE name = 'sqlite_sequence'`).Scan(&hasSeq).Error; err != nil {
		return nil, err
	}
	if hasSeq > 0 {
		snap.hasSequence = true
		seqRows, err := dumpRows(gdb, "sqlite_sequence")
		if err != nil {
			return nil, err
		}
		snap.sequenceScript = joinSchemaStatements(seqRows)
	}
	snap.dirtyCheckQueries = buildDirtyCheckQueries(snap.emptyTables)
	return snap, nil
}

// buildDirtyCheckQueries splits UNION ALL EXISTS probes into chunks of 200
// so the query stays well below SQLite's SQLITE_MAX_COMPOUND_SELECT (500).
func buildDirtyCheckQueries(tables []string) []string {
	const chunkSize = 200
	var queries []string
	for i := 0; i < len(tables); i += chunkSize {
		end := min(i+chunkSize, len(tables))
		parts := make([]string, 0, end-i)
		for _, tbl := range tables[i:end] {
			escaped := strings.ReplaceAll(tbl, "'", "''")
			parts = append(parts, fmt.Sprintf("SELECT '%s' WHERE EXISTS(SELECT 1 FROM %s)", escaped, quoteIdent(tbl)))
		}
		queries = append(queries, strings.Join(parts, " UNION ALL "))
	}
	return queries
}

func (p *InMemoryTestPool) reset(entry *pooledDB) error {
	db := uncheckedDB(entry.gdb)
	snap := p.snap

	// Reject connections with ATTACHed databases or TEMP schema objects.
	// Note: SQLite lazily attaches the built-in "temp" schema when
	// sqlite_temp_master is queried, so only schemas other than "main"/"temp"
	// indicate an ATTACHed database; temp objects are checked below.
	dbListRows, err := entry.sqlDB.Query(`PRAGMA database_list`)
	if err != nil {
		return err
	}
	for dbListRows.Next() {
		var seq int
		var name, file string
		if err := dbListRows.Scan(&seq, &name, &file); err != nil {
			_ = dbListRows.Close()
			return err
		}
		if name != "main" && name != "temp" {
			_ = dbListRows.Close()
			return errPoolSchemaChanged
		}
	}
	if err := dbListRows.Err(); err != nil {
		_ = dbListRows.Close()
		return err
	}
	if err := dbListRows.Close(); err != nil {
		return err
	}
	var tempObjects int64
	if err := entry.sqlDB.QueryRow(`SELECT count(*) FROM sqlite_temp_master`).Scan(&tempObjects); err != nil {
		return err
	}
	if tempObjects != 0 {
		return errPoolSchemaChanged
	}

	// Verify schema objects and inspect triggers using raw sqlDB (avoids GORM reflection).
	masterRows, err := entry.sqlDB.Query(`SELECT type, name, tbl_name, COALESCE(sql, '') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%'`)
	if err != nil {
		return err
	}
	nonTriggers := 0
	var dropTriggers []string
	currentTriggers := map[string]string{}
	for masterRows.Next() {
		var typ, name, tblName, sqlText string
		if err := masterRows.Scan(&typ, &name, &tblName, &sqlText); err != nil {
			_ = masterRows.Close()
			return err
		}
		if typ == "trigger" {
			currentTriggers[name] = sqlText
			if wantSQL, ok := snap.triggers[name]; !ok || wantSQL != sqlText {
				dropTriggers = append(dropTriggers, name)
			}
			continue
		}
		nonTriggers++
		if wantSQL, ok := snap.objects[typ+":"+name]; !ok || wantSQL != sqlText {
			_ = masterRows.Close()
			return errPoolSchemaChanged
		}
	}
	if err := masterRows.Err(); err != nil {
		_ = masterRows.Close()
		return err
	}
	if err := masterRows.Close(); err != nil {
		return err
	}
	if nonTriggers != len(snap.objects) {
		return errPoolSchemaChanged
	}
	if err := verifyMigrationMarkers(entry.sqlDB, snap.migrations); err != nil {
		return err
	}

	recreateTriggers := map[string]bool{}
	for name, wantSQL := range snap.triggers {
		if gotSQL, ok := currentTriggers[name]; !ok || gotSQL != wantSQL {
			recreateTriggers[name] = true
		}
	}

	// Find which empty-by-default tables gained rows using prepared UNION ALL probes.
	if err := entry.ensureDirtyStmts(snap.dirtyCheckQueries); err != nil {
		return err
	}
	var dirtyEmpty []string
	for _, stmt := range entry.dirtyStmts {
		rows, err := stmt.Query()
		if err != nil {
			return err
		}
		for rows.Next() {
			var tbl string
			if err := rows.Scan(&tbl); err != nil {
				_ = rows.Close()
				return err
			}
			dirtyEmpty = append(dirtyEmpty, tbl)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}

	// Seeded tables with triggers (e.g. maintenance_phase) are only reset when
	// their rows actually changed, avoiding trigger drop/recreate on every run.
	var seededToReset []seededTable
	for _, st := range snap.seededTables {
		if st.hasTriggers {
			curRows, err := dumpRows(entry.gdb, st.name)
			if err != nil {
				return err
			}
			if slices.Equal(curRows, st.rows) {
				continue
			}
		}
		seededToReset = append(seededToReset, st)
	}

	dropSet := map[string]bool{}
	for _, name := range dropTriggers {
		dropSet[name] = true
	}
	dropTableTriggers := func(tbl string) {
		for _, tr := range snap.triggerTables[tbl] {
			dropSet[tr] = true
			recreateTriggers[tr] = true
		}
	}
	for _, tbl := range dirtyEmpty {
		dropTableTriggers(tbl)
	}
	for _, st := range seededToReset {
		dropTableTriggers(st.name)
	}

	// Reset connection-scoped PRAGMAs outside the transaction (SQLite ignores
	// PRAGMA foreign_keys changes inside a transaction).
	resetPragmas := fmt.Sprintf(
		"PRAGMA foreign_keys=OFF; PRAGMA ignore_check_constraints=OFF; PRAGMA recursive_triggers=OFF; %s;",
		busyTimeout(writerBusyTimeout),
	)
	if _, err := entry.sqlDB.Exec(resetPragmas); err != nil {
		return err
	}

	dropList := make([]string, 0, len(dropSet))
	for tr := range dropSet {
		dropList = append(dropList, tr)
	}
	sort.Strings(dropList)
	var sb strings.Builder
	for _, tr := range dropList {
		fmt.Fprintf(&sb, "DROP TRIGGER IF EXISTS %s;\n", quoteIdent(tr))
	}
	for _, tbl := range dirtyEmpty {
		fmt.Fprintf(&sb, "DELETE FROM %s;\n", quoteIdent(tbl))
	}
	for _, st := range seededToReset {
		fmt.Fprintf(&sb, "DELETE FROM %s;\n", quoteIdent(st.name))
		sb.WriteString(st.insertSQL)
	}
	if snap.hasSequence {
		sb.WriteString(`DELETE FROM "sqlite_sequence";` + "\n")
		sb.WriteString(snap.sequenceScript)
	}
	for _, name := range snap.triggerOrder {
		if recreateTriggers[name] {
			terminateSQLStatement(&sb, snap.triggers[name])
		}
	}

	tx, err := entry.sqlDB.Begin()
	if err != nil {
		return err
	}
	if script := sb.String(); script != "" {
		if _, err := tx.Exec(script); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return restampMeteringAnchor(db, time.Now().UTC())
}

func verifyMigrationMarkers(sqlDB *sql.DB, want []migrationMarker) error {
	rows, err := sqlDB.Query(`SELECT version, name FROM "schema_migrations" ORDER BY version, name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	i := 0
	for rows.Next() {
		var version int
		var name string
		if err := rows.Scan(&version, &name); err != nil {
			return err
		}
		if i >= len(want) || want[i].version != version || want[i].name != name {
			return errPoolSchemaChanged
		}
		i++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if i != len(want) {
		return errPoolSchemaChanged
	}
	return nil
}
