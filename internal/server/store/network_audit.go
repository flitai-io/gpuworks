package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

// CreateNetworkAudited persists a network and records its audit event in the
// same transaction.
func (s *Store) CreateNetworkAudited(ctx context.Context, by Audit, net *Network) (*Network, error) {
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := networkNameFreeTx(tx, net.Name, 0); err != nil {
			return err
		}
		if err := tx.Create(net).Error; err != nil {
			return err
		}
		id := net.ID
		rec.afterCommit(func() { s.Bus.PublishChange("network", uintKey(id), "created") })
		return rec.ok(NetworkAuditObject(net))
	})
	if err != nil {
		return nil, err
	}
	return net, nil
}

// UpdateNetworkAudited replaces a network's editable fields and records its
// audit event in the same transaction. Unchanged fields record no event.
func (s *Store) UpdateNetworkAudited(ctx context.Context, by Audit, n *Network) (*Network, error) {
	var updated Network
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var existing Network
		if err := tx.First(&existing, n.ID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := networkNameFreeTx(tx, n.Name, n.ID); err != nil {
			return err
		}
		if existing.Name == n.Name && existing.Description == n.Description && existing.Roles == n.Roles &&
			existing.Type == n.Type && existing.CIDR == n.CIDR && existing.Interface == n.Interface {
			updated = existing
			rec.unchanged()
			return nil
		}
		updates := map[string]any{
			"name": n.Name, "description": n.Description, "roles": n.Roles, "type": n.Type,
			"cidr": n.CIDR, "interface": n.Interface,
		}
		if err := tx.Model(&Network{}).Where("id = ?", n.ID).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.First(&updated, n.ID).Error; err != nil {
			return err
		}
		id := updated.ID
		rec.afterCommit(func() { s.Bus.PublishChange("network", uintKey(id), "updated") })
		return rec.ok(NetworkAuditObject(&updated))
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

func networkNameFreeTx(tx *gorm.DB, name string, self uint) error {
	var count int64
	if err := tx.Model(&Network{}).Where("lower(name) = lower(?) AND id <> ?", name, self).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrNetworkNameTaken
	}
	return nil
}

// DeleteNetworkAudited removes a network with its attachments and test runs
// and records its audit event in the same transaction.
func (s *Store) DeleteNetworkAudited(ctx context.Context, by Audit, id uint) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var n Network
		if err := tx.First(&n, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := tx.Delete(&Network{}, id).Error; err != nil {
			return err
		}
		if err := tx.Where("network_id = ?", id).Delete(&NetworkAttachment{}).Error; err != nil {
			return err
		}
		if err := tx.Where("network_id = ?", id).Delete(&NetworkTestRun{}).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.Bus.PublishChange("network", uintKey(id), "deleted") })
		return rec.ok(NetworkAuditObject(&n))
	})
}

// CreateNetworkAttachmentAudited attaches a network to a node or a label and
// records the audit event in the same transaction.
func (s *Store) CreateNetworkAttachmentAudited(ctx context.Context, by Audit, a *NetworkAttachment) (*NetworkAttachment, error) {
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var n Network
		if err := tx.First(&n, a.NetworkID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		q := tx.Model(&NetworkAttachment{}).Where("network_id = ?", a.NetworkID)
		if a.NodeID != 0 {
			q = q.Where("node_id = ?", a.NodeID)
		} else {
			q = q.Where("node_id = 0 AND label_key = ? AND label_value = ?", a.LabelKey, a.LabelValue)
		}
		var count int64
		if err := q.Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrNetworkAttachmentExists
		}
		if err := tx.Create(a).Error; err != nil {
			return err
		}
		netID := a.NetworkID
		rec.afterCommit(func() { s.Bus.PublishChange("network", uintKey(netID), "attached") })
		return rec.ok(NetworkAuditObject(&n))
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}

// NetworkBatchAttachOutcome is one node's outcome in AttachNetworkNodesAudited.
type NetworkBatchAttachOutcome struct {
	NodeUUID string
	Status   string // "attached" | "already" | "not_found"
}

// AttachNetworkNodesAudited attaches networkID to each listed node UUID in one
// transaction, recording one ok event per newly attached node and one refused
// event per missing node. A batch where every node was already attached marks
// the request unchanged and leaves no events.
func (s *Store) AttachNetworkNodesAudited(ctx context.Context, by Audit, networkID uint, uuids []string) ([]NetworkBatchAttachOutcome, error) {
	seen := map[string]bool{}
	ordered := make([]string, 0, len(uuids))
	for _, raw := range uuids {
		uuid := strings.TrimSpace(raw)
		if uuid == "" || seen[uuid] {
			continue
		}
		seen[uuid] = true
		ordered = append(ordered, uuid)
	}
	var results []NetworkBatchAttachOutcome
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var n Network
		if err := tx.First(&n, networkID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		obj := NetworkAuditObject(&n)
		results = make([]NetworkBatchAttachOutcome, 0, len(ordered))
		attached, refused := 0, 0
		for _, uuid := range ordered {
			var node Node
			err := tx.Select("id", "uuid").Where("uuid = ?", uuid).First(&node).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				results = append(results, NetworkBatchAttachOutcome{NodeUUID: uuid, Status: "not_found"})
				if err := rec.refused(messages.ErrorNetworkAttachmentTargetInvalid, obj); err != nil {
					return err
				}
				refused++
				continue
			}
			if err != nil {
				return err
			}
			var count int64
			if err := tx.Model(&NetworkAttachment{}).Where("network_id = ? AND node_id = ?", networkID, node.ID).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				results = append(results, NetworkBatchAttachOutcome{NodeUUID: uuid, Status: "already"})
				continue
			}
			if err := tx.Create(&NetworkAttachment{NetworkID: networkID, NodeID: node.ID, HCAs: EncodeStringList(nil)}).Error; err != nil {
				return err
			}
			results = append(results, NetworkBatchAttachOutcome{NodeUUID: uuid, Status: "attached"})
			if err := rec.ok(obj); err != nil {
				return err
			}
			attached++
		}
		if attached > 0 {
			rec.afterCommit(func() { s.Bus.PublishChange("network", uintKey(networkID), "attached") })
		}
		if attached == 0 && refused == 0 {
			rec.unchanged()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

// UpdateNetworkAttachmentLabelAudited changes a label attachment's selector
// and records its audit event in the same transaction. Unchanged selectors
// record no event.
func (s *Store) UpdateNetworkAttachmentLabelAudited(ctx context.Context, by Audit, networkID, id uint, key, value string) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var n Network
		if err := tx.First(&n, networkID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		var att NetworkAttachment
		if err := tx.Where("network_id = ? AND id = ?", networkID, id).Take(&att).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if att.NodeID != 0 {
			return ErrNetworkAttachmentNotLabel
		}
		if att.LabelKey == key && att.LabelValue == value {
			rec.unchanged()
			return nil
		}
		duplicates := tx.Model(&NetworkAttachment{}).Select("1").
			Where("network_id = ? AND node_id = 0 AND id <> ? AND label_key = ? AND label_value = ?", networkID, id, key, value)
		res := tx.Model(&NetworkAttachment{}).
			Where("network_id = ? AND id = ? AND node_id = 0 AND NOT EXISTS (?)", networkID, id, duplicates).
			Updates(map[string]any{"label_key": key, "label_value": value})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNetworkAttachmentExists
		}
		rec.afterCommit(func() { s.Bus.PublishChange("network", uintKey(networkID), "attachment_updated") })
		return rec.ok(NetworkAuditObject(&n))
	})
}

// UpdateNetworkAttachmentOverridesAudited replaces a node attachment's
// overrides and records its audit event in the same transaction. Unchanged
// overrides record no event.
func (s *Store) UpdateNetworkAttachmentOverridesAudited(ctx context.Context, by Audit, networkID, id uint, iface, ip string, hcas []string) (*NetworkAttachment, error) {
	var updated NetworkAttachment
	encoded := EncodeStringList(hcas)
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var n Network
		if err := tx.First(&n, networkID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		var att NetworkAttachment
		if err := tx.Where("id = ? AND network_id = ?", id, networkID).First(&att).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if att.Interface == iface && att.IP == ip && att.HCAs == encoded {
			updated = att
			rec.unchanged()
			return nil
		}
		if err := tx.Model(&NetworkAttachment{}).Where("id = ? AND network_id = ?", id, networkID).
			Updates(map[string]any{"interface": iface, "ip": ip, "hcas": encoded}).Error; err != nil {
			return err
		}
		if err := tx.First(&updated, id).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.Bus.PublishChange("network", uintKey(networkID), "attachment_updated") })
		return rec.ok(NetworkAuditObject(&n))
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// DeleteNetworkAttachmentAudited detaches one attachment and records its audit
// event in the same transaction.
func (s *Store) DeleteNetworkAttachmentAudited(ctx context.Context, by Audit, networkID, id uint) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var n Network
		if err := tx.First(&n, networkID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		res := tx.Where("id = ? AND network_id = ?", id, networkID).Delete(&NetworkAttachment{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		rec.afterCommit(func() { s.Bus.PublishChange("network", uintKey(networkID), "detached") })
		return rec.ok(NetworkAuditObject(&n))
	})
}

// PinNetworkRailsAudited replaces pinned RDMA rails on one network and records
// its audit event in the same transaction. An edit that leaves every node's
// pinned rails unchanged records no event.
func (s *Store) PinNetworkRailsAudited(ctx context.Context, by Audit, networkID uint, rails map[uint][]string) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var n Network
		if err := tx.First(&n, networkID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if len(rails) == 0 {
			rec.unchanged()
			return nil
		}
		nodeIDs := make([]uint, 0, len(rails))
		for id := range rails {
			nodeIDs = append(nodeIDs, id)
		}
		slices.Sort(nodeIDs)
		changed := false
		for _, nodeID := range nodeIDs {
			list := rails[nodeID]
			encoded := EncodeStringList(list)
			var att NetworkAttachment
			err := tx.Where("network_id = ? AND node_id = ?", networkID, nodeID).First(&att).Error
			switch {
			case errors.Is(err, gorm.ErrRecordNotFound):
				if len(list) == 0 {
					continue
				}
				if err := tx.Create(&NetworkAttachment{NetworkID: networkID, NodeID: nodeID, HCAs: encoded}).Error; err != nil {
					return err
				}
				changed = true
			case err != nil:
				return err
			default:
				if att.HCAs == encoded {
					continue
				}
				if err := tx.Model(&att).Update("hcas", encoded).Error; err != nil {
					return err
				}
				changed = true
			}
		}
		if !changed {
			rec.unchanged()
			return nil
		}
		rec.afterCommit(func() { s.Bus.PublishChange("network", uintKey(networkID), "attachment_updated") })
		return rec.ok(NetworkAuditObject(&n))
	})
}

// StartNetworkTestRunAudited records a new running test and its audit event in
// the same transaction.
func (s *Store) StartNetworkTestRunAudited(ctx context.Context, by Audit, run *NetworkTestRun) (*NetworkTestRun, error) {
	now := time.Now().UTC()
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		obj := ManagementNetworkAuditObject()
		if run.NetworkID != 0 {
			var n Network
			if err := tx.First(&n, run.NetworkID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrNotFound
				}
				return err
			}
			obj = NetworkAuditObject(&n)
		}
		if err := tx.Model(&NetworkTestRun{}).
			Where("network_id = ? AND status = ? AND started_at < ?", run.NetworkID, NetworkTestRunning, now.Add(-networkTestStale)).
			Updates(map[string]any{"status": NetworkTestInterrupted, "finished_at": now}).Error; err != nil {
			return err
		}
		var running int64
		if err := tx.Model(&NetworkTestRun{}).Where("network_id = ? AND status = ?", run.NetworkID, NetworkTestRunning).Count(&running).Error; err != nil {
			return err
		}
		if running > 0 {
			return ErrNetworkTestRunning
		}
		run.Status, run.StartedAt, run.FinishedAt = NetworkTestRunning, now, nil
		if err := tx.Create(run).Error; err != nil {
			return err
		}
		netID, runID := run.NetworkID, run.ID
		rec.afterCommit(func() {
			s.Bus.PublishChange("network", uintKey(netID), "test_started")
			s.Bus.PublishChange("network_test", uintKey(runID), "started")
		})
		return rec.ok(obj)
	})
	if err != nil {
		return nil, err
	}
	return run, nil
}
