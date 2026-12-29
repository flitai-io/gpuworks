package store

import (
	"context"
	"encoding/json"
	"errors"
	"maps"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/nodelabel"
)

// SetNodeLabels replaces the user-managed map. Node telemetry never writes
// these labels.
func (s *Store) SetNodeLabels(uuid string, labels map[string]string) (*Node, error) {
	if err := nodelabel.ValidateWritten(labels); err != nil {
		return nil, err
	}
	return s.updateNodeLabels(context.Background(), nil, uuid, "labels", func(map[string]string) map[string]string { return labels })
}

// SetNodeLabelsAudited replaces the user-managed label map and records the
// audit event in the same transaction. Unchanged labels record no event.
func (s *Store) SetNodeLabelsAudited(ctx context.Context, by Audit, uuid string, labels map[string]string) (*Node, error) {
	if err := nodelabel.ValidateWritten(labels); err != nil {
		return nil, err
	}
	return s.updateNodeLabels(ctx, &by, uuid, "labels", func(map[string]string) map[string]string { return labels })
}

func (s *Store) updateNodeLabels(ctx context.Context, by *Audit, uuid, reason string, update func(map[string]string) map[string]string) (*Node, error) {
	write := func(tx *gorm.DB, rec *auditTx) error {
		var n Node
		if err := tx.Where("uuid = ?", uuid).First(&n).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		current, err := NodeLabels(n.Labels)
		if err != nil {
			return err
		}
		labels := update(current)
		if err := nodelabel.ValidateWritten(labels); err != nil {
			return err
		}
		if labels == nil {
			labels = map[string]string{}
		}
		if rec != nil && maps.Equal(current, labels) {
			rec.unchanged()
			return nil
		}
		if err := checkCacheDeletionLabels(tx, n.ID, labels); err != nil {
			return err
		}
		raw, err := json.Marshal(labels)
		if err != nil {
			return err
		}
		if err := tx.Model(&Node{}).Where("id = ?", n.ID).Update("labels", string(raw)).Error; err != nil {
			return err
		}
		if rec != nil {
			rec.afterCommit(func() { s.publishNode(uuid, reason) })
			return rec.ok(NodeAuditObject(&n))
		}
		return nil
	}
	var err error
	if by != nil {
		err = s.auditedTx(ctx, *by, txOn(s.db), write)
	} else {
		err = s.db.Transaction(func(tx *gorm.DB) error { return write(tx, nil) })
		if err == nil {
			s.publishNode(uuid, reason)
		}
	}
	if err != nil {
		return nil, err
	}
	return s.NodeWithGPUs(uuid)
}
