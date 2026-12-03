package store

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Column bounds of an app instance's observation.
const (
	appStateMax   = 16
	appCodeMax    = 64
	appMessageMax = 512
	appReasonMax  = 256
	// appStepMax bounds the step and the probe's error class.
	appStepMax = 32
)

// ApplyAppStatuses persists a batch of reports in one transaction. A report
// lands only on an instance placed on the node that sent it, only when it
// changes something, and never over a newer generation (the container a
// restart is replacing must not overwrite its successor's pending state).
// The instances it changed are announced after the commit.
func (s *Store) ApplyAppStatuses(reports []approw.StatusReport) error {
	if len(reports) == 0 {
		return nil
	}
	now := time.Now().UTC()
	var changed []string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		changed = changed[:0]
		for _, r := range reports {
			st := r.Status
			state, code, message := truncate(st.State, appStateMax), truncate(st.Code, appCodeMax), truncate(st.Message, appMessageMax)
			step := truncate(st.Step, appStepMax)
			var probe proto.AppProbe
			if st.Probe != nil {
				probe = proto.AppProbe{Status: st.Probe.Status, Error: truncate(st.Probe.Error, appStepMax)}
			}
			updates := map[string]any{"state": state, "code": code, "message": message, "updated_at": now,
				"step": step, "probe_status": probe.Status, "probe_error": probe.Error}
			same := "state = ? AND code = ? AND message = ? AND step = ? AND probe_status = ? AND probe_error = ?"
			args := []any{state, code, message, step, probe.Status, probe.Error}
			if sb := st.Sandbox; sb != nil {
				reason := truncate(sb.Reason, appReasonMax)
				updates["sandbox_available"], updates["sandbox_reason"] = sb.Available, reason
				updates["sandbox_containers"], updates["sandbox_memory_bytes"] = sb.Containers, sb.MemoryBytes
				same += " AND sandbox_available = ? AND sandbox_reason = ? AND sandbox_containers = ? AND sandbox_memory_bytes = ?"
				args = append(args, sb.Available, reason, sb.Containers, sb.MemoryBytes)
			}
			q := tx.Model(&AppInstance{}).Where("id = ? AND node_id = ?", st.ID, r.NodeID)
			if st.Generation > 0 {
				q = q.Where("generation <= ?", st.Generation)
			}
			res := q.Where("NOT ("+same+")", args...).Updates(updates)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected > 0 {
				changed = append(changed, st.ID)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range changed {
		s.publishApp(id, approw.ChangeStatus)
	}
	return nil
}

func appNode(n Node) approw.Node {
	return approw.Node{ID: n.ID, UUID: n.UUID, Name: n.DisplayName(), ServerURL: n.ServerURL, CPUCores: n.CPUCores}
}

// AppNodeByID is a node as apps see it, or ErrNotFound: one read by primary
// key.
func (s *Store) AppNodeByID(id uint) (approw.Node, error) {
	var n Node
	if err := s.reader().Where("id = ?", id).First(&n).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return approw.Node{}, errAppRowNotFound
		}
		return approw.Node{}, err
	}
	return appNode(n), nil
}

// AppNodeByUUID is AppNodeByID by the node's UUID (its unique index).
func (s *Store) AppNodeByUUID(uuid string) (approw.Node, error) {
	n, err := s.NodeByUUID(uuid)
	if err != nil {
		return approw.Node{}, appNotFound(err)
	}
	return appNode(*n), nil
}

// OnlineAppNodes lists the nodes the store holds online, oldest first: the
// candidates of an instance that keeps no data. Read on create only.
func (s *Store) OnlineAppNodes() ([]approw.Node, error) {
	var rows []Node
	if err := s.reader().Where("state = ?", NodeStateOnline).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]approw.Node, 0, len(rows))
	for _, n := range rows {
		out = append(out, appNode(n))
	}
	return out, nil
}

// AppStorage is a storage as apps see it, or ErrNotFound.
func (s *Store) AppStorage(id uint) (approw.Storage, error) {
	st, err := s.StorageByID(id)
	if err != nil {
		return approw.Storage{}, appNotFound(err)
	}
	return appStorage(*st), nil
}

// AppStorageNodes lists the nodes where a storage applies, is ready and is
// writable: where an instance keeping its data there can run. Read on create
// only.
func (s *Store) AppStorageNodes(storageID uint) ([]approw.Node, error) {
	storage, err := s.StorageByID(storageID)
	if err != nil {
		return nil, appNotFound(err)
	}
	states, err := s.StorageNodeStates(storage.ID)
	if err != nil {
		return nil, err
	}
	var out []approw.Node
	for _, state := range states {
		if state.State != proto.StorageStateReady || !state.Writable {
			continue
		}
		node, err := s.NodeByID(state.NodeID)
		if err != nil {
			continue
		}
		if _, applies, err := s.EffectiveStorageForNode(storage, node); err != nil || !applies {
			continue
		}
		out = append(out, appNode(*node))
	}
	return out, nil
}
