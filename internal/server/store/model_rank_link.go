package store

import (
	"errors"

	"gorm.io/gorm"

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

// The three ways a model_files row takes part in a link, as SQL conditions.
// Only the model_rank_*.go files read local_rank_links: every other query
// composes these conditions and the scopes below
// (TestLocalRankLinksAreReadInOnePlace).
const (
	// fileOfLocalRank: the file, borrowed or transferred, of a derived model.
	fileOfLocalRank = "EXISTS (SELECT 1 FROM local_rank_links WHERE rank_model_id = model_files.model_id)"
	// borrowedRankFile: a subdirectory read in place under its source.
	borrowedRankFile = "EXISTS (SELECT 1 FROM local_rank_links WHERE rank_file_id = model_files.id)"
	// localRankSource: a registered copy whose subdirectories are borrowed.
	localRankSource = "EXISTS (SELECT 1 FROM local_rank_links WHERE source_file_id = model_files.id)"
)

// Exclude only models owned by the server. A human-registered subfolder
// and every artifact of a public repository retain their original visibility.
func visibleModels(db *gorm.DB) *gorm.DB {
	return db.Where("NOT EXISTS (SELECT 1 FROM local_rank_links WHERE rank_model_id = models.id)")
}

// A transfer cannot replace the registered source or one of its read-only
// subdirectories, even if an agent has reported the directory absent.
func writableModelFiles(db *gorm.DB) *gorm.DB {
	return db.Where("NOT " + borrowedRankFile).Where("NOT " + localRankSource)
}

// mayBeLocalRank excludes without a read the models no link can name.
func mayBeLocalRank(m *Model) bool {
	return m.Source == "local" && m.ArtifactSubfolder != ""
}

// IsLocalDirectory reports whether m is a complete directory registered from
// a node, the only kind of model ranks can be derived from.
func (m *Model) IsLocalDirectory() bool {
	return m.Source == "local" && m.ArtifactSubfolder == ""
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

// LocalRankRoot is the registration m was derived from, or zero for an
// independent model. Use it when the model is already loaded: most models
// need no read.
func (s *Store) LocalRankRoot(m *Model) (uint, error) {
	if !mayBeLocalRank(m) {
		return 0, nil
	}
	return s.LocalRankRootID(m.ID)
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
	if !mayBeLocalRank(m) {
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

// hasLocalRankLinks reports whether m is a derived model or the source of
// some: either way its identity is part of an inspected generation.
func hasLocalRankLinks(tx *gorm.DB, m *Model) (bool, error) {
	if m.Source != "local" {
		return false, nil
	}
	var n int64
	err := localRankLinks(tx).Where("source.model_id = ? OR rank_model_id = ?", m.ID, m.ID).Count(&n).Error
	return n != 0, err
}

// visibleModelsWithRanks reads the names of the user's models in ids and, in
// the same statement, which derived model belongs to which of them: a batch
// of ordinary models costs no read more than it did without ranks.
func visibleModelsWithRanks(tx *gorm.DB, ids []uint) (models []Model, owners map[uint]uint, err error) {
	var rows []struct {
		ID             uint
		Name, SourceID string
		RankModelID    uint
	}
	if err := visibleModels(tx).Model(&Model{}).
		Select("DISTINCT models.id, models.name, models.source_id, ranks.rank_model_id").
		Joins("LEFT JOIN model_files AS source ON source.model_id = models.id").
		Joins("LEFT JOIN local_rank_links AS ranks ON ranks.source_file_id = source.id").
		Where("models.id IN ?", ids).Scan(&rows).Error; err != nil {
		return nil, nil, err
	}
	owners = make(map[uint]uint)
	seen := make(map[uint]bool, len(rows))
	for _, row := range rows {
		if !seen[row.ID] {
			seen[row.ID] = true
			models = append(models, Model{ID: row.ID, Name: row.Name, SourceID: row.SourceID})
		}
		if row.RankModelID != 0 {
			owners[row.RankModelID] = row.ID
		}
	}
	return models, owners, nil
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

// localRankUsers are the deployments of every tenant that read a derived
// rank, joined to the registered copies (source) that rank is borrowed from.
// A source can be in use with no live instance on its node or storage.
func localRankUsers(db *gorm.DB) *gorm.DB {
	return acrossTenants(db).db.Model(&Deployment{}).
		Joins("JOIN local_rank_links ON local_rank_links.rank_model_id = deployments.model_id").
		Joins("JOIN model_files AS source ON source.id = local_rank_links.source_file_id")
}

// localRankNodeUsers is localRankUsers by the source's node (@ids), as SQL for
// a UNION: a nested query would be a read of its own inside the statement.
const localRankNodeUsers = `SELECT deployments.id, source.node_id FROM deployments
JOIN local_rank_links ON local_rank_links.rank_model_id = deployments.model_id
JOIN model_files AS source ON source.id = local_rank_links.source_file_id
WHERE source.node_id IN @ids AND source.node_id > 0`

// shownAsSource replaces a borrowed subdirectory's id with the source file
// the user registered, in a query over model_files.
func shownAsSource(q *gorm.DB) *gorm.DB {
	return q.Joins("LEFT JOIN local_rank_links ON local_rank_links.rank_file_id = model_files.id").
		Select("DISTINCT COALESCE(local_rank_links.source_file_id, model_files.id) AS model_file_id, instances.deployment_id")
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
