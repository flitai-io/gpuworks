package store

import (
	"errors"
	"path/filepath"
	"strings"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
)

// LocalRankLink identifies a read-only subdirectory of a registered local
// copy. The derived model has ordinary model files for transfers on other
// nodes. Only a source file and its exact subdirectory have a link.
// Ownership: platform.
type LocalRankLink struct {
	RankFileID       uint `gorm:"primaryKey;autoIncrement:false"`
	SourceFileID     uint `gorm:"not null;uniqueIndex:idx_local_rank_source,priority:1"`
	RankModelID      uint `gorm:"not null;index;uniqueIndex:idx_local_rank_source,priority:2"`
	ObservedRevision string
}

// LocalRankPlan names the inspected copies and pending models of the
// template's primary weights. Models shares the pointers the deployment
// transaction binds, including previously materialized ranks. A transaction
// fills the IDs before calling BindSnapshot. Discard the plan after an error:
// those IDs may have been rolled back.
type LocalRankPlan struct {
	Root   *Model
	Files  []ModelFile
	Models []*Model
	// Only a revision verified on disk, never the template's declaration.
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

// Exclude only models owned by the server. A human-registered subfolder
// and every artifact of a public repository retain their original visibility.
func visibleModels(db *gorm.DB) *gorm.DB {
	return db.Where("NOT EXISTS (SELECT 1 FROM local_rank_links WHERE rank_model_id = models.id)")
}

func (s *Store) GetVisibleModel(id uint) (*Model, error) {
	var m Model
	err := visibleModels(s.reader()).First(&m, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Store) VisibleModels(sourceIDs ...string) ([]Model, error) {
	return listModels(visibleModels(s.reader()), sourceIDs)
}

// The source file owns the registration ID. The deployment snapshot keeps
// its own creation-time ID, but live operations always follow the source.
func localRankLinks(db *gorm.DB) *gorm.DB {
	return db.Model(&LocalRankLink{}).
		Joins("JOIN model_files AS source ON source.id = local_rank_links.source_file_id")
}

func localRankIDs(db *gorm.DB, rootID uint) *gorm.DB {
	return localRankLinks(db).Select("rank_model_id").Where("source.model_id = ?", rootID)
}

// LocalRankRootID returns zero for an independent model.
func (s *Store) LocalRankRootID(modelID uint) (uint, error) {
	return localRankRootID(s.reader(), modelID)
}

func localRankRootID(db *gorm.DB, modelID uint) (uint, error) {
	var source struct{ ModelID uint }
	err := localRankLinks(db).Select("source.model_id").Where("rank_model_id = ?", modelID).Limit(1).Find(&source).Error
	return source.ModelID, err
}

// An existing internal model cannot become the identity of a later user
// registration, even if the new file is on a different node.
func checkLocalRankRegistration(tx *gorm.DB, m *Model) error {
	if m.Source != "local" || m.ArtifactSubfolder == "" {
		return nil
	}
	root, err := localRankRootID(tx, m.ID)
	if err != nil {
		return err
	}
	if root != 0 {
		return ErrStateChanged
	}
	return nil
}

// localRankOwners expands only registrations that own a requested shard.
func localRankOwners(db *gorm.DB, ids []uint) (map[uint]uint, error) {
	roots := localRankLinks(db).Select("source.model_id").Where("rank_model_id IN ?", ids)
	var links []struct{ RankModelID, ModelID uint }
	if err := localRankLinks(db).Distinct("rank_model_id", "source.model_id").
		Where("source.model_id IN (?)", roots).Scan(&links).Error; err != nil {
		return nil, err
	}
	owners := make(map[uint]uint, len(links))
	for _, link := range links {
		owners[link.RankModelID] = link.ModelID
	}
	return owners, nil
}

// An unknown placement cannot prove that a participating node's copy is idle.
func localRankBindings(d Deployment) map[uint]uint {
	nodes, err := d.StoredNodeIDs()
	if err != nil || len(nodes) == 0 {
		return nil
	}
	selection, err := deploy.DecodeCatalogSelection([]byte(d.CatalogSelectionSnapshot))
	if err != nil || len(selection.RankWeights) != len(nodes) {
		return nil
	}
	bindings := make(map[uint]uint, len(nodes))
	for rank, node := range nodes {
		id, ok := selection.RankWeightModelID(rank)
		if !ok || bindings[node] != 0 || (rank == 0 && id != d.ModelID) {
			return nil
		}
		bindings[node] = id
	}
	return bindings
}

// LocalRankModels reads a previously committed set, including any ranks
// that are not needed for a smaller deployment.
func (s *Store) LocalRankModels(rootModelID uint) ([]Model, error) {
	var models []Model
	db := s.reader()
	err := db.Where("id IN (?)", localRankIDs(db, rootModelID)).Order("id").Find(&models).Error
	return models, err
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
	if root.Source != "local" || root.ArtifactSubfolder != "" {
		return ErrStateChanged
	}
	// An edit before the first link exists cannot reach the pending rows.
	// Refuse this plan so it cannot reintroduce the previous contract.
	if root.Operations != plan.Root.Operations || root.InputModalities != plan.Root.InputModalities {
		return ErrStateChanged
	}
	// A local directory can be replaced in place without changing file
	// sizes. Never reuse a generation pinned to a different commit.
	// Gaining or losing a version marker also breaks continuity: the
	// existing target copies cannot be proven to match the new evidence.
	var conflicts int64
	links := localRankLinks(tx).Where("source.model_id = ?", root.ID)
	if len(plan.ObservedRevision) == 40 && isCommitRevision(plan.ObservedRevision) {
		plan.ObservedRevision = strings.ToLower(plan.ObservedRevision)
		links = links.Where("LOWER(COALESCE(observed_revision, '')) <> ?", plan.ObservedRevision)
	} else {
		links = links.Where("COALESCE(observed_revision, '') <> ?", plan.ObservedRevision)
	}
	if err := links.Count(&conflicts).Error; err != nil {
		return err
	}
	if conflicts != 0 {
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
