package deployment

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/pkg/model/modelmetadata"
)

// LocalRankCandidate allows a user to select a registered directory for a
// rank-scoped template. It does not qualify the whole directory as a rank's
// artifact (ADR 0076). Only create can check what the source node holds.
func LocalRankCandidate(source inferencecatalog.WeightSource, model *store.Model) bool {
	return model != nil && model.Source == "local" && model.ArtifactSubfolder == "" &&
		deploy.RankScopedSubfolder(source.Subfolder) && !strings.ContainsAny(source.Subfolder, `/\`) &&
		source.RepoID != "" &&
		strings.EqualFold(model.SourceID, source.RepoID) &&
		(model.Revision == "local" || !revisionConflicts(source, model))
}

// localRankSource selects the declaration that actually names the chosen
// directory. Another mirror may have a different repository or revision.
func (sel *templateSelection) localRankSource(root *store.Model) (weightSource, bool) {
	if !sel.rankScoped() || root.Source != "local" || root.ArtifactSubfolder != "" {
		return weightSource{}, false
	}
	if sel.ExplicitProvider && sel.Weight.Provider != "local" {
		return weightSource{}, false
	}
	if LocalRankCandidate(sel.Weight, root) {
		return sel.Weight, true
	}
	if !sel.ExplicitProvider {
		for _, source := range SpecWeightSources(sel.Spec) {
			if LocalRankCandidate(source, root) {
				return source, true
			}
		}
	}
	return weightSource{}, false
}

// Only an observation from the files can identify a local copy. A template's
// revision can rule a copy out, but cannot establish what is on disk.
type localRankWeights struct {
	rootID           uint
	expectedRevision string
	observedRevision string
	files            []store.ModelFile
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
		return nil, err
	}
	byFolder := make(map[string]*store.Model, len(existing))
	for i := range existing {
		m := &existing[i]
		if m.Source != root.Source || m.SourceID != root.SourceID || m.Revision != root.Revision {
			return nil, plan.invalid(count, "identity_changed")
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
		return nil, err
	}
	plan := &localRankWeights{rootID: root.ID, expectedRevision: source.Revision}
	if plan.expectedRevision == "local" {
		plan.expectedRevision = ""
	}
	if root.Revision != "" && root.Revision != "local" {
		plan.expectedRevision = root.Revision
	}
	storages, err := s.d.Store.ListStorages()
	if err != nil {
		return nil, err
	}
	local := make(map[uint]bool, len(storages))
	for _, storage := range storages {
		local[storage.ID] = storage.Type == proto.StorageLocal
	}
	for _, file := range files {
		if !file.Ready() {
			continue
		}
		if !local[file.StorageID] || file.NodeID == 0 || !filepath.IsAbs(file.Path) {
			return nil, plan.invalid(count, "not_local_directory")
		}
		plan.files = append(plan.files, file)
	}
	if len(plan.files) == 0 {
		return nil, productError(messages.ErrorModelSourceUnavailable, "no registered local copy is available", map[string]any{"model_id": root.ID, "reason": "no_local_copy"})
	}
	return plan, nil
}

func (p *localRankWeights) invalid(count int, reason string) error {
	return productError(messages.ErrorLocalRankWeightsInvalid, fmt.Sprintf("check that the local model has %d matching rank directories", count), map[string]any{"model_id": p.rootID, "count": count, "reason": reason})
}

// inspectLocalRanks is create-only: /evaluate must not call model.inspect_dir.
// Every copy the controller can use must have the same layout and sizes. A
// plain directory name never certifies a rank, version or complete group.
func (c *createState) inspectLocalRanks() error {
	plan := c.selection.localRanks
	if plan == nil {
		return nil
	}
	weights := c.selection.RankWeights
	nodes, err := c.s.d.Store.NodeUUIDsByID()
	if err != nil {
		return err
	}
	for i, file := range plan.files {
		in, err := c.inspectRankSource(file, nodes[file.NodeID])
		if err != nil {
			return err
		}
		if in.Path != file.Path || !in.HasDeclaredFiles() || len(in.RankDirectories) != len(weights) {
			return plan.invalid(len(weights), "incomplete_local_ranks")
		}
		// A task may be unknown for preconverted weights. Other findings
		// (for example an unreadable companion) do not certify a safe split.
		for _, finding := range in.Findings {
			if finding.Check != "unknown_task" {
				return plan.invalid(len(weights), "directory_findings")
			}
		}
		for _, rev := range []string{file.Revision, in.RankRevision} {
			if rev == "" || rev == "local" {
				continue
			}
			if (plan.expectedRevision != "" && plan.expectedRevision != rev) ||
				(plan.observedRevision != "" && plan.observedRevision != rev) {
				return plan.invalid(len(weights), "revision_conflict")
			}
			plan.observedRevision = rev
		}
		for rank, dir := range in.RankDirectories {
			weight := &weights[rank]
			if dir.Rank != rank || dir.Subfolder != weight.Subfolder || dir.SizeBytes <= 0 {
				return plan.invalid(len(weights), "wrong_rank_directory")
			}
			if (i > 0 || weight.StoreModelID != plan.rootID) && weight.LocalBytes != dir.SizeBytes {
				return plan.invalid(len(weights), "rank_size_changed")
			}
			weight.LocalBytes = dir.SizeBytes
			c.selection.pendingRankModels[rank].WeightBytes = dir.SizeBytes
		}
	}
	return nil
}

func (c *createState) inspectRankSource(file store.ModelFile, nodeUUID string) (modelmetadata.DirInspection, error) {
	var in modelmetadata.DirInspection
	params := map[string]any{"model_id": file.ModelID, "node": nodeUUID}
	if nodeUUID == "" || c.s.d.CallNode == nil {
		return in, productError(messages.ErrorModelSourceUnavailable, "local directory inspection is unavailable", params)
	}
	// Match the original local registration: a node-local directory may be
	// outside the default storage path. The agent checks shared boundaries.
	raw, err := c.s.d.CallNode(c.ctx, nodeUUID, proto.RPCModelInspectDir, map[string]any{"path": file.Path, "local_registration": true})
	if errors.Is(err, proto.ErrRPCUnknownMethod) {
		return in, wrapProductError(messages.ErrorAgentUpgradeRequired, "upgrade the agent to inspect local weights", params, err)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return in, err
	}
	if err == nil {
		err = json.Unmarshal(raw, &in)
	}
	if err != nil {
		return in, wrapProductError(messages.ErrorModelSourceUnavailable, "the local weight directory could not be inspected", params, err)
	}
	return in, nil
}

// bindLocalRanks exchanges temporary planning IDs for pending registrations.
// The store allocates real IDs and binds source files together with the
// deployment. The root itself must receive no inference or metadata backfill.
func (c *createState) bindLocalRanks(spec *store.TemplateDeploymentSpec) {
	plan := c.selection.localRanks
	if plan == nil {
		return
	}
	spec.LocalRanks = &store.LocalRankPlan{RootModelID: plan.rootID, Files: plan.files, ObservedRevision: plan.observedRevision}
	for _, w := range c.selection.RankWeights {
		m := c.selection.pendingRankModels[w.Rank]
		if w.Rank == 0 {
			m = c.model
		}
		if m.ID == plan.rootID {
			m.ID = 0
		}
		spec.LocalRanks.Models = append(spec.LocalRanks.Models, m)
	}
	spec.ModelID = c.model.ID
}
