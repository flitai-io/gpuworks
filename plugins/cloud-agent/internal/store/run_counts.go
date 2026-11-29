package store

import "context"

type RunCounts struct {
	Queued    int64 `json:"queued"`
	Running   int64 `json:"running"`
	Unknown   int64 `json:"unknown"`
	Completed int64 `json:"completed"`
	Failed    int64 `json:"failed"`
}

// RunCounts observes one database snapshot, including queued runs with no lease.
// Counts are independent of task-history pagination and runtime availability.
func (s *Store) RunCounts(ctx context.Context) (counts RunCounts, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(state='queued'),0),COALESCE(SUM(state='running'),0),COALESCE(SUM(state='unknown'),0),COALESCE(SUM(state='completed'),0),COALESCE(SUM(state='failed'),0) FROM tasks`).Scan(&counts.Queued, &counts.Running, &counts.Unknown, &counts.Completed, &counts.Failed)
	return
}
