package deployment

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Only an observation from the files can identify a local copy. A template's
// revision can rule a copy out, but cannot establish what is on disk.
// It lives from the selection of a local directory to the create's commit.
type localRankWeights struct {
	root             *store.Model
	declaration      weightSource
	observedRevision string
	files            []store.ModelFile
	locations        *store.ModelSourceSnapshot
	nodeUUIDs        map[uint]string
}

// isPending reports whether m stands for a rank that create has yet to
// register, planned under its root's id (deploy.RankWeight.PendingLocal).
func (p *localRankWeights) isPending(m *store.Model) bool {
	return p != nil && m.ID == p.root.ID
}

// planLocalRanks is read-only. Existing ranks carry their own locations. For
// a new rank, use the root ID to answer storage and peer questions until the
// creation transaction assigns an artifact ID. Plan using one rank's size:
// planning multiplies the runtime estimate by the number of ranks.
func (s *Service) planLocalRanks(sel *templateSelection, root *store.Model, source weightSource) (*store.Model, error) {
	count := max(sel.WeightRanks, 1)
	if err := checkMaximumNodes(count); err != nil {
		return nil, err
	}
	plan, err := s.localRankSources(root, source, count)
	if err != nil {
		return nil, err
	}
	existing, err := s.d.Store.LocalRankModels(root.ID)
	if err != nil {
		return nil, internal(err)
	}
	byFolder := make(map[string]*store.Model, len(existing))
	for i := range existing {
		m := &existing[i]
		if m.Source != root.Source || m.SourceID != root.SourceID || m.Revision != root.Revision {
			return nil, plan.invalid(count, "identity_changed", nil)
		}
		byFolder[m.ArtifactSubfolder] = m
	}
	sel.Weight = source
	sel.localRanks = plan
	sel.pendingRankModels = make(map[int]*store.Model, count)
	sel.RankWeights = make([]deploy.RankWeight, count)
	for rank := range count {
		part := deploy.ExpandRankSubfolder(source.Subfolder, rank)
		model := byFolder[part]
		if model == nil {
			model = &store.Model{ID: root.ID, Source: root.Source, SourceID: root.SourceID, Revision: root.Revision, ArtifactSubfolder: part,
				Name: root.Name, Arch: cmp.Or(root.Arch, sel.Model.Architecture), QuantLabel: cmp.Or(root.QuantLabel, sel.Spec.Quantization),
				WeightBytes: sel.Spec.WeightBytes, Meta: root.Meta,
				Dtype: root.Dtype, ContextLength: cmp.Or(root.ContextLength, sel.Model.ContextLength), Precision: root.Precision}
			if model.WeightBytes <= 0 && root.WeightBytes > 0 {
				model.WeightBytes = 1 + (root.WeightBytes-1)/int64(count)
			}
		}
		// Users edit the registered model. Reusing a rank's file identity
		// must still snapshot the current settings for this deployment.
		model.Operations, model.InputModalities = root.Operations, root.InputModalities
		sel.pendingRankModels[rank] = model
		sel.RankWeights[rank] = deploy.RankWeight{Rank: rank, Subfolder: part, StoreModelID: model.ID, LocalRootID: root.ID, LocalBytes: model.WeightBytes}
	}
	return sel.pendingRankModels[0], nil
}

// localRankSources includes every copy the planner could use as a peer.
// A shared or cache location cannot supply a local directory binding.
func (s *Service) localRankSources(root *store.Model, source weightSource, count int) (*localRankWeights, error) {
	files, err := s.d.Store.ModelFilesForModel(root.ID)
	if err != nil {
		return nil, internal(err)
	}
	plan := &localRankWeights{root: root, declaration: source, nodeUUIDs: map[uint]string{}}
	for _, file := range files {
		if !file.Ready() {
			continue
		}
		if file.NodeID == 0 {
			return nil, plan.invalid(count, "not_local_directory", map[string]any{"storage_id": file.StorageID})
		}
		plan.files = append(plan.files, file)
		plan.nodeUUIDs[file.NodeID] = ""
	}
	if len(plan.files) == 0 {
		return nil, conflict(productError(messages.ErrorModelSourceUnavailable, "no registered local copy is available", map[string]any{"model_id": root.ID, "reason": "no_local_copy"}))
	}
	nodes, err := s.d.Store.NodesForLabelsByID(slices.Collect(maps.Keys(plan.nodeUUIDs)), false)
	if err != nil {
		return nil, internal(err)
	}
	holders := make([]*store.Node, len(nodes))
	for i := range nodes {
		holders[i] = &nodes[i]
		plan.nodeUUIDs[nodes[i].ID] = nodes[i].UUID
	}
	storages, err := s.d.Store.ListStorages()
	if err != nil {
		return nil, internal(err)
	}
	plan.locations, err = s.d.Store.ModelSourcesFrom(holders, plan.files, storages)
	if err != nil {
		return nil, internal(err)
	}
	for _, file := range plan.files {
		if _, err := plan.hostPath(file, count); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

// Pin the lookup to the exact copy, even when a node has several. Source
// applies the node's storage scope and checks deletion reservations on every
// call, including the last check before an inspection (ADR 0034).
func (p *localRankWeights) hostPath(file store.ModelFile, count int) (string, error) {
	src := p.locations.Source(file.ModelID, file.NodeID, store.SourceRules{Pinned: []uint{file.StorageID}})
	loc := src.Location
	if src.Action != store.SourceReady || loc.File == nil || loc.File.ID != file.ID || p.nodeUUIDs[file.NodeID] == "" {
		return "", conflict(productError(messages.ErrorModelSourceUnavailable, "the registered copy is unavailable", map[string]any{
			"model_id": p.root.ID, "node": p.nodeUUIDs[file.NodeID], "storage_id": file.StorageID,
			"reason": cmp.Or(src.Reason, loc.Reason, "no_local_copy"),
		}))
	}
	if loc.Storage.Type != proto.StorageLocal || !filepath.IsAbs(loc.HostPath) {
		return "", p.invalid(count, "not_local_directory", p.sourceParams(file))
	}
	return loc.HostPath, nil
}

func (p *localRankWeights) sourceParams(file store.ModelFile) map[string]any {
	return map[string]any{"node": p.nodeUUIDs[file.NodeID], "storage_id": file.StorageID}
}

func (p *localRankWeights) invalid(count int, reason string, params map[string]any) error {
	if params == nil {
		params = map[string]any{}
	}
	params["model_id"], params["count"], params["reason"] = p.root.ID, count, reason
	return invalid(productError(messages.ErrorLocalRankWeightsInvalid, fmt.Sprintf("check that the local model has %d matching shard directories", count), params))
}

// checkLocalRankSaveTo refuses a shared destination: a rank is read from its
// node's own copy, and a shared one would have to be downloaded.
func (s *Service) checkLocalRankSaveTo(sel templateSelection, source *dto.ModelSource) error {
	if sel.localRanks == nil || source == nil || source.StorageID == 0 {
		return nil
	}
	storage, err := s.d.Store.StorageByID(source.StorageID)
	if err != nil || !proto.StorageShared(storage.Type) {
		return nil //nolint:nilerr // resolveSaveToStorage reports a missing storage.
	}
	return productError(messages.ErrorStorageTypeInvalid, "local rank weights are saved to local storage", map[string]any{"storage_id": storage.ID})
}

// bindLocalRanks exchanges temporary planning IDs for pending registrations.
// The store allocates real IDs and binds source files together with the
// deployment. The root itself must receive no inference or metadata backfill.
func (c *createState) bindLocalRanks(spec *store.TemplateDeploymentSpec) {
	plan := c.selection.localRanks
	if plan == nil {
		return
	}
	spec.LocalRanks = &store.LocalRankPlan{Root: plan.root, Files: plan.files, ObservedRevision: plan.observedRevision}
	for _, w := range c.selection.RankWeights {
		m := c.selection.pendingRankModels[w.Rank]
		if w.Rank == 0 {
			m = c.model
		}
		if w.PendingLocal() {
			m.ID = 0
		}
		spec.LocalRanks.Models = append(spec.LocalRanks.Models, m)
	}
	spec.ModelID = c.model.ID
}
