package store

import (
	"maps"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
)

// SetComputeContainersIdleAcrossTenants records since when each running compute
// container of since is idle, nil while it is in use, in one transaction. One
// that no longer runs is left alone.
func (s *Store) SetComputeContainersIdleAcrossTenants(since map[string]*time.Time) error {
	var written []ComputeContainer
	err := s.db.Transaction(func(tx *gorm.DB) error {
		written = nil
		return inChunks(slices.Sorted(maps.Keys(since)), func(chunk []string) error {
			var running []ComputeContainer
			if err := acrossTenants(tx).db.Select("id", "tenant_id").Where("id IN ? AND state = ?", chunk, proto.ComputeContainerRunning).
				Find(&running).Error; err != nil {
				return err
			}
			written = append(written, running...)
			return writeIdle(tx, running, since)
		})
	})
	if err != nil {
		return err
	}
	for _, w := range written {
		s.computeContainerChanged(w.TenantID, w.ID, false)
	}
	return nil
}

// writeIdle writes the idle start of every one of rows in one statement: a
// sweep may note thousands at once, and the writer is held meanwhile.
func writeIdle(tx *gorm.DB, rows []ComputeContainer, since map[string]*time.Time) error {
	if len(rows) == 0 {
		return nil
	}
	ids := make([]string, len(rows))
	var cases strings.Builder
	args := make([]any, 0, 2*len(rows))
	for i, w := range rows {
		ids[i] = w.ID
		cases.WriteString(" WHEN ? THEN ?")
		args = append(args, w.ID, utcTime(since[w.ID]))
	}
	return acrossTenants(tx).db.Model(&ComputeContainer{}).Where("id IN ?", ids).
		Update("idle_since", gorm.Expr("CASE id"+cases.String()+" END", args...)).Error
}
