package store

import (
	"fmt"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Retain the state-conflict classification for file, storage and node
// operations while giving single and batch deletion a useful refusal.
var errLocalRankTransferActive = messages.WrapProductError(messages.ErrorModelTransferActive, ErrModelTransferActive.Error(), nil, ErrStateChanged)

// RetireStaleLocalRanks forgets the ranks derived from rootID when the
// directory no longer holds what they were bound to: another commit, a gained
// or lost version marker, or a shard of another size (sizes by subfolder).
// Their copies on other nodes cannot be proven to match the new contents. It
// reports whether it retired them, and refuses with ErrLocalRanksInUse while a
// deployment still reads the old generation.
func (s *Store) RetireStaleLocalRanks(rootID uint, observedRevision string, sizes map[string]int64) (bool, error) {
	retired := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		stale, err := localRankRevisionChanged(tx, rootID, observedRevision)
		if err != nil {
			return err
		}
		var ranks []Model
		if err := tx.Select("id", "artifact_subfolder", "weight_bytes").Where("id IN (?)", localRankIDs(tx, rootID)).Find(&ranks).Error; err != nil {
			return err
		}
		for _, rank := range ranks {
			if size, ok := sizes[rank.ArtifactSubfolder]; ok && size != rank.WeightBytes {
				stale = true
			}
		}
		if !stale {
			return nil
		}
		retired = true
		return s.discardLocalRanks(tx, []uint{rootID})
	})
	return retired && err == nil, err
}

// ErrLocalRanksInUse refuses to forget derived ranks a deployment reads.
var ErrLocalRanksInUse = fmt.Errorf("local ranks are in use: %w", ErrStateChanged)

// discardLocalRanks only forgets derived records. It never sends a delete
// request to a node: the source directories belong to the registered root.
// A file replacement also invalidates all target caches of that generation.
func (s *Store) discardLocalRanks(tx *gorm.DB, roots []uint) error {
	if len(roots) == 0 {
		return nil
	}
	var ids []uint
	if err := localRankLinks(tx).Where("source.model_id IN ?", roots).Distinct("rank_model_id").Pluck("rank_model_id", &ids).Error; err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	var n int64
	if err := acrossTenants(tx).db.Model(&Deployment{}).Where("model_id IN ?", ids).Count(&n).Error; err != nil {
		return err
	}
	if n != 0 {
		return ErrLocalRanksInUse
	}
	if busy, err := s.rankRemovalRefusals(tx, ids); err != nil {
		return err
	} else if len(busy) != 0 {
		for _, reason := range busy {
			if reason == ErrCacheDeletionPending {
				return reason
			}
		}
		return errLocalRankTransferActive
	}
	for _, entity := range []any{&ModelFile{}, &Profile{}} {
		if err := tx.Where("model_id IN ?", ids).Delete(entity).Error; err != nil {
			return err
		}
	}
	if err := tx.Where("rank_model_id IN ?", ids).Delete(&LocalRankLink{}).Error; err != nil {
		return err
	}
	return tx.Where("id IN ?", ids).Delete(&Model{}).Error
}

// A source can own copies on other nodes and storages. Check both the
// in-process reservation and the durable intent before forgetting a copy.
func (s *Store) rankRemovalRefusals(tx *gorm.DB, rankIDs []uint) (map[uint]error, error) {
	if len(rankIDs) == 0 {
		return nil, nil
	}
	var files []ModelFile
	if err := tx.Distinct("model_id", "state").Where("model_id IN ? AND state IN ?", rankIDs, modelTransferStates).Find(&files).Error; err != nil {
		return nil, err
	}
	busy := make(map[uint]error)
	for _, f := range files {
		if f.State == proto.MFDeleting {
			busy[f.ModelID] = ErrCacheDeletionPending
		} else if busy[f.ModelID] == nil {
			busy[f.ModelID] = errLocalRankTransferActive
		}
	}
	pending := s.modelFiles.deletingModels(0)
	for _, id := range rankIDs {
		if pending[id] {
			busy[id] = ErrCacheDeletionPending
		}
	}
	return busy, nil
}

// A source file ID is stable across path changes, so a link must be retired
// before its registered row can name different bytes. Scope this to the
// linked source: replacing another copy of the model must not retire it.
func (s *Store) detachLocalRankSources(tx *gorm.DB, files *gorm.DB) error {
	var roots []uint
	if err := localRankLinks(tx).Where("source_file_id IN (?)", files).Distinct("source.model_id").Pluck("source.model_id", &roots).Error; err != nil {
		return err
	}
	return s.discardLocalRanks(tx, roots)
}

func rankFileLink(db *gorm.DB, id uint) (LocalRankLink, error) {
	var link LocalRankLink
	err := db.Where("rank_file_id = ? OR source_file_id = ?", id, id).Limit(1).Find(&link).Error
	return link, err
}

func (s *Store) detachLocalRankSource(tx *gorm.DB, id uint) error {
	link, err := rankFileLink(tx, id)
	if err != nil {
		return err
	}
	if link.SourceFileID == 0 {
		return nil
	}
	if link.RankFileID == id {
		// A borrowed directory is never a writable destination.
		return ErrStateChanged
	}
	var source ModelFile
	if err := tx.Select("model_id").First(&source, link.SourceFileID).Error; err != nil {
		return err
	}
	return s.discardLocalRanks(tx, []uint{source.ModelID})
}

func (s *Store) replaceLocalRankSource(tx *gorm.DB, file *ModelFile, path string, size int64) error {
	if file.ID == 0 || file.NodeID == 0 || (file.Path == path && file.SizeBytes == size) {
		return nil
	}
	return s.detachLocalRankSource(tx, file.ID)
}

// A reconnect reports MFPresent and the entire byte count for every
// registered directory. A borrowed directory is already counted at its
// root. Keep both rows' locations and sizes pinned to the same generation.
// A changed size must not let re-registration skip invalidating old copies.
func (s *Store) reportLocalRankSource(file *ModelFile, st proto.ModelFileStatus) (bool, error) {
	link, err := rankFileLink(s.reader(), file.ID)
	if err != nil || link.SourceFileID == 0 {
		return false, err
	}
	if st.Acquisition != file.Acquisition || (st.Path != "" && st.Path != file.Path) {
		return true, nil
	}
	state := proto.MFAbsent
	if proto.ModelFileStateReady(st.State) && (st.BytesTotal == 0 || st.BytesTotal == file.SizeBytes) {
		state = proto.MFRegistered
		if file.Acquisition != proto.ModelAcquireRegistered {
			state = proto.MFPresent
		}
	} else if !proto.ModelFileStateReady(st.State) && st.State != proto.MFAbsent {
		return true, nil
	}
	if state == file.State {
		return true, nil
	}
	res := s.db.Model(&ModelFile{}).Where("id = ? AND state = ? AND path = ? AND size_bytes = ?", file.ID, file.State, file.Path, file.SizeBytes).
		Updates(map[string]any{"state": state, "message": st.Message})
	if res.Error == nil && res.RowsAffected > 0 {
		s.publishModelFile(file.ID, state)
	}
	return true, res.Error
}

// Include deployments using derived ranks in file-level removal checks.
// One link per (source file, rank model) makes this a bounded set query.
func localRankSourceUsers(db *gorm.DB, ids []uint, out map[uint][]uint) error {
	var rows []struct {
		SourceFileID uint
		DeploymentID uint
	}
	err := localRankUsers(db).
		Select("source.id AS source_file_id, deployments.id AS deployment_id").
		Where("source.id IN ?", ids).Scan(&rows).Error
	if err != nil {
		return err
	}
	for _, r := range rows {
		out[r.SourceFileID] = append(out[r.SourceFileID], r.DeploymentID)
	}
	return nil
}

// Deleting a source node also retires its derived copies. Attribute a
// refusal to that node so an unrelated node can still be deleted.
func (s *Store) rankSourceNodeRefusals(tx *gorm.DB, nodes []uint) (map[uint]error, error) {
	var sources []struct{ NodeID, RankModelID uint }
	// Only a linked source retires its whole registration. Include ranks
	// borrowed from other copies of that same registration as well.
	removed := nodeRowsOf(tx, nodes).Model(&ModelFile{}).Select("node_id, model_id").
		Where(localRankSource)
	if err := localRankLinks(tx).Select("DISTINCT removed.node_id, rank_model_id").
		Joins("JOIN (?) AS removed ON removed.model_id = source.model_id", removed).
		Scan(&sources).Error; err != nil {
		return nil, err
	}
	ids := make([]uint, len(sources))
	for i, source := range sources {
		ids[i] = source.RankModelID
	}
	busy, err := s.rankRemovalRefusals(tx, sortedUnique(ids))
	if err != nil {
		return nil, err
	}
	out := make(map[uint]error)
	for _, source := range sources {
		if reason := busy[source.RankModelID]; reason != nil && out[source.NodeID] != ErrCacheDeletionPending {
			out[source.NodeID] = reason
		}
	}
	return out, nil
}

// A target can report before its event cancels the source RPC. A derived
// rank retries automatically, so that RPC must not undo an explicit refusal
// or cancellation. Only an interruption or fallback yields to the source
// (proto.PeerTargetReportYieldsToSource). Check at write time.
func beforeLocalRankRefusal(q *gorm.DB) *gorm.DB {
	return q.Where("((state <> ? OR transfer_error_code IN ?) AND transfer_error_code <> ?) OR NOT "+fileOfLocalRank,
		proto.MFFailed, proto.PeerTargetYieldingCodes(), messages.ErrorPeerTransferCanceled)
}
