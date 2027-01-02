package store

import (
	"errors"
	"path/filepath"
	"strings"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
)

// LocalRankPlan names the inspected copies and pending models of the
// template's primary weights. Models shares the pointers the deployment
// transaction binds, including previously materialized ranks. A transaction
// fills the IDs before calling BindSnapshot. Discard the plan after an error:
// those IDs may have been rolled back.
type LocalRankPlan struct {
	Root   *Model
	Files  []ModelFile
	Models []*Model
	// ObservedRevision is the commit found on disk, never the template's
	// declaration, in the one spelling of modelrepo.FullCommit; empty when the
	// directory names none. The store only compares it for equality.
	ObservedRevision string
}

// The controller must see exactly the IDs that the transaction registered.
func (p *LocalRankPlan) matchesSnapshot(snapshot string) bool {
	selection, err := deploy.DecodeCatalogSelection([]byte(snapshot))
	if err != nil || len(selection.RankWeights) != len(p.Models) {
		return false
	}
	for i, m := range p.Models {
		if id, ok := selection.RankWeightModelID(i); !ok || id != m.ID {
			return false
		}
	}
	return true
}

// holdLocalRankSources keeps each inspected source from being evicted until
// release. An eviction must see either the reservation or the committed
// links, so the caller releases only after its transaction has ended.
func (s *Store) holdLocalRankSources(plan *LocalRankPlan) (release func(), err error) {
	var held []func()
	release = func() {
		for _, f := range held {
			f()
		}
	}
	if plan == nil {
		return release, nil
	}
	for i := range plan.Files {
		f, err := s.modelFiles.acquire(modelFileRef(&plan.Files[i]), false)
		if err != nil {
			release()
			return func() {}, err
		}
		held = append(held, f)
	}
	return release, nil
}

// checkReusedModel decides whether a create may use got, the row that already
// holds the identity of the pending model want. Another create may have
// registered a rank since inspection: the inspected size must not be replaced
// by a different winning row, and only a plan may name a derived model. A nil
// plan is a create without local ranks.
func (p *LocalRankPlan) checkReusedModel(tx *gorm.DB, got, want *Model) error {
	if !mayBeLocalRank(want) {
		return nil
	}
	owner, err := localRankRootID(tx, got.ID)
	switch {
	case err != nil:
		return err
	case p == nil && owner == 0:
		return nil
	case p == nil:
		return ErrStateChanged
	case owner == 0:
		// Only a visible, independent registration may be named.
		return errors.Join(ErrStateChanged, &ModelRegisteredError{Model: got})
	case got.WeightBytes != want.WeightBytes:
		return ErrStateChanged
	}
	return nil
}

// bindLocalRanksTx rechecks facts read before scheduling. On failure the
// enclosing transaction rolls back every model, file, link and deployment.
func bindLocalRanksTx(tx *gorm.DB, plan *LocalRankPlan, primary *Model, inserted map[uint]bool) error {
	if plan.Root == nil || plan.Root.ID == 0 || len(plan.Models) == 0 || len(plan.Files) == 0 || primary == nil || plan.Models[0] != primary {
		return ErrStateChanged
	}
	var root Model
	if err := tx.First(&root, plan.Root.ID).Error; err != nil {
		return err
	}
	if !root.IsLocalDirectory() {
		return ErrStateChanged
	}
	// An edit before the first link exists cannot reach the pending rows.
	// Refuse this plan so it cannot reintroduce the previous contract.
	if root.Operations != plan.Root.Operations || root.InputModalities != plan.Root.InputModalities {
		return ErrStateChanged
	}
	if changed, err := localRankRevisionChanged(tx, root.ID, plan.ObservedRevision); err != nil {
		return err
	} else if changed {
		return ErrStateChanged
	}
	seen := make(map[uint]bool, len(plan.Models))
	for _, m := range plan.Models {
		if m == nil || m.ID == 0 || seen[m.ID] || m.Source != root.Source || !strings.EqualFold(m.SourceID, root.SourceID) || m.Revision != root.Revision || m.ArtifactSubfolder == "" || checkModelSubfolder(m) != nil || m.WeightBytes <= 0 {
			return ErrStateChanged
		}
		seen[m.ID] = true
		if !inserted[m.ID] {
			// A pre-existing identity can be reused only if this root already
			// owns it. In particular, never adopt a user's own subfolder model.
			var n int64
			if err := modelIdentityQuery(tx.Model(&Model{}), m).Where("id = ? AND weight_bytes = ? AND id IN (?)", m.ID, m.WeightBytes, localRankIDs(tx, root.ID)).Count(&n).Error; err != nil {
				return err
			}
			if n != 1 {
				return ErrStateChanged
			}
		}
	}
	for _, file := range plan.Files {
		if err := bindLocalRankCopy(tx, plan, file); err != nil {
			return err
		}
	}
	return nil
}

// A local directory can be replaced in place without changing file sizes.
// Never reuse a generation pinned to a different commit. Gaining or losing a
// version marker also breaks continuity: the existing target copies cannot be
// proven to match the new evidence. Create retires such a generation first
// (RetireStaleLocalRanks); the bind checks again inside its transaction.
func localRankRevisionChanged(tx *gorm.DB, rootID uint, observed string) (bool, error) {
	var n int64
	err := localRankLinks(tx).Where("source.model_id = ? AND COALESCE(observed_revision, '') <> ?", rootID, observed).Count(&n).Error
	return n != 0, err
}

func bindLocalRankCopy(tx *gorm.DB, plan *LocalRankPlan, expected ModelFile) error {
	if expected.ID == 0 || expected.NodeID == 0 || expected.ModelID != plan.Root.ID || !filepath.IsAbs(expected.Path) || !expected.Ready() {
		return ErrStateChanged
	}
	var file ModelFile
	if err := tx.First(&file, expected.ID).Error; err != nil {
		return err
	}
	if modelFileRef(&file) != modelFileRef(&expected) || file.State != expected.State || file.Path != expected.Path || file.SizeBytes != expected.SizeBytes || file.Revision != expected.Revision {
		return ErrStateChanged
	}
	var storage Storage
	if err := tx.Select("type").First(&storage, file.StorageID).Error; err != nil {
		return err
	}
	if storage.Type != proto.StorageLocal {
		return ErrStateChanged
	}
	if err := checkNodeDirectoryOverlap(tx, modelFileRef(&file), file.Path, file.ID); err != nil {
		return err
	}
	for _, rank := range plan.Models {
		if err := linkLocalRankFile(tx, file, rank, plan.ObservedRevision); err != nil {
			return err
		}
	}
	return nil
}

func linkLocalRankFile(tx *gorm.DB, file ModelFile, rank *Model, observedRevision string) error {
	path, err := proto.JoinWithin(file.Path, rank.ArtifactSubfolder)
	if err != nil {
		return err
	}
	ref := FileRef{ModelID: rank.ID, StorageID: file.StorageID, NodeID: file.NodeID}
	var child ModelFile
	err = refQuery(tx, ref).First(&child).Error
	if err == nil {
		if child.State != proto.MFRegistered || child.Acquisition != proto.ModelAcquireRegistered || child.Path != path || child.SizeBytes != rank.WeightBytes {
			return ErrStateChanged
		}
		var n int64
		if err := tx.Model(&LocalRankLink{}).Where("rank_file_id = ? AND source_file_id = ? AND rank_model_id = ?", child.ID, file.ID, rank.ID).Count(&n).Error; err != nil {
			return err
		}
		if n != 1 {
			return ErrStateChanged
		}
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	child = ModelFile{ModelID: rank.ID, StorageID: file.StorageID, NodeID: file.NodeID, Path: path, State: proto.MFRegistered, Acquisition: proto.ModelAcquireRegistered, SizeBytes: rank.WeightBytes, Revision: file.Revision}
	if err := tx.Create(&child).Error; err != nil {
		return err
	}
	return tx.Create(&LocalRankLink{
		RankFileID: child.ID, RankModelID: rank.ID,
		SourceFileID: file.ID, ObservedRevision: observedRevision,
	}).Error
}
