package store

import (
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// The task center's reads (ADR 0148): each owner's rows in a taskrow.Window,
// the rows in progress through the owner's state index and the ended ones
// through an index on the time the list is ordered by, each half bounded by
// the window's limit. Nothing is written here.

// taskCols names how one table is cut into a task window: the time it is
// ordered by and the zone its writers store that time in (the driver keeps
// a time as text in the zone it was given, so a bound compares only in the
// same zone; every owner here writes UTC), its ID (numeric or text) and its
// state column.
type taskCols struct {
	time, id, state string
	loc             *time.Location
	numericID       bool
	// endedByState reads the ended half through an index that leads with
	// the state (state, time): for owners whose ended states are a few
	// failures among many rows that are not tasks at all.
	endedByState bool
}

// taskWindowMaxLimit bounds one half's read whatever a caller asks.
const taskWindowMaxLimit = 101

func (c taskCols) idParam(id string) any {
	if c.numericID {
		n, _ := strconv.ParseUint(id, 10, 64)
		return n
	}
	return id
}

// bound cuts q at the window's cursor.
func (c taskCols) bound(q *gorm.DB, w taskrow.Window) *gorm.DB {
	at := w.At.In(c.loc)
	switch w.Mode {
	case taskrow.BoundBefore:
		return q.Where(c.time+" < ?", at)
	case taskrow.BoundAtOrBefore:
		return q.Where(c.time+" <= ?", at)
	case taskrow.BoundTuple:
		// A row value, so the planner walks the (time, id) index once
		// rather than ORing two ranges and sorting what they read.
		return q.Where("("+c.time+", "+c.id+") < (?, ?)", at, c.idParam(w.ID))
	}
	return q
}

// taskHalves reads the window's two halves of the rows base selects, each
// newest first and at most the window's limit: the rows in progress by the
// state index, the ended ones by the time index (the state test is written
// +state so the planner walks the time index rather than every ended row of
// the state index). The halves are disjoint; the caller orders the union.
func taskHalves[T any](base func() *gorm.DB, c taskCols, w taskrow.Window) ([]T, error) {
	limit := w.Limit
	if limit <= 0 || limit > taskWindowMaxLimit {
		limit = taskWindowMaxLimit
	}
	order := c.time + " DESC, " + c.id + " DESC"
	var out []T
	if len(w.ActiveStates) > 0 {
		var rows []T
		q := c.bound(base().Where(c.state+" IN ?", w.ActiveStates), w)
		if err := q.Order(order).Limit(limit).Find(&rows).Error; err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	if len(w.EndedStates) > 0 {
		var rows []T
		stateCol := "+" + c.state
		if c.endedByState {
			stateCol = c.state
		}
		q := c.bound(base().Where(stateCol+" IN ?", w.EndedStates).Where(c.time+" >= ?", w.Since.In(c.loc)), w)
		if err := q.Order(order).Limit(limit).Find(&rows).Error; err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}

// likeText is the LIKE pattern of text anywhere, its wildcards escaped
// (ESCAPE '\').
func likeText(text string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(text) + "%"
}

// TaskNodeRefs is the UUID and name of the nodes of ids, one read.
func (s *Store) TaskNodeRefs(ids []uint) (map[uint]taskrow.NodeRef, error) {
	refs, err := s.NodeRefsByID(ids)
	if err != nil {
		return nil, err
	}
	out := make(map[uint]taskrow.NodeRef, len(refs))
	for id, r := range refs {
		out[id] = taskrow.NodeRef{UUID: r.UUID, Name: r.Name}
	}
	return out, nil
}

// TaskNodeIDByUUID is a node's row ID by its UUID, 0 when there is none.
func (s *Store) TaskNodeIDByUUID(uuid string) (uint, error) {
	var ids []uint
	if err := s.reader().Model(&Node{}).Where("uuid = ?", uuid).Limit(1).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	return ids[0], nil
}

// addTaskCenterIndexes indexes the times the task center orders each
// owner's ended rows by (ADR 0148): app job runs and benchmark runs by
// creation, network tests by start, model files and image transfers by
// their last change within a state (they record no end time). Each table
// may be missing on a database a later migration creates it in.
func addTaskCenterIndexes(db *gorm.DB) error {
	indexes := []struct{ table, stmt string }{
		{"app_job_runs", "CREATE INDEX IF NOT EXISTS idx_app_job_runs_created ON app_job_runs(created_at, id)"},
		{"benchmark_runs", "CREATE INDEX IF NOT EXISTS idx_benchmark_runs_created ON benchmark_runs(created_at, id)"},
		{"network_test_runs", "CREATE INDEX IF NOT EXISTS idx_network_test_runs_started ON network_test_runs(started_at, id)"},
		{"model_files", "CREATE INDEX IF NOT EXISTS idx_model_files_state_updated ON model_files(state, updated_at, id)"},
		{"image_nodes", "CREATE INDEX IF NOT EXISTS idx_image_nodes_state_updated ON image_nodes(state, updated_at, id)"},
	}
	for _, ix := range indexes {
		if !db.Migrator().HasTable(ix.table) {
			continue
		}
		if err := db.Exec(ix.stmt).Error; err != nil {
			return err
		}
	}
	return nil
}
