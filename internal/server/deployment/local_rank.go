package deployment

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/pkg/model/modelmetadata"
)

// LocalRankCandidate allows a user to select a registered directory for a
// rank-scoped, unmanaged template. Only create can qualify the individual
// directories as artifacts by checking the source node (ADR 0076).
func LocalRankCandidate(source inferencecatalog.WeightSource, model *store.Model, managed bool) bool {
	return !managed && model != nil && model.Source == "local" && model.ArtifactSubfolder == "" &&
		deploy.RankScopedSubfolder(source.Subfolder) && !strings.ContainsAny(source.Subfolder, `/\`) &&
		source.RepoID != "" &&
		strings.EqualFold(model.SourceID, source.RepoID) &&
		!localRevisionConflict(source.Provider, source.Revision, model.Revision)
}

// localRankSource selects the declaration that actually names the chosen
// directory. Another mirror may have a different repository or revision.
func (sel *templateSelection) localRankSource(root *store.Model, managed bool) (weightSource, bool) {
	if !sel.rankScoped() || root.Source != "local" || root.ArtifactSubfolder != "" {
		return weightSource{}, false
	}
	if sel.ExplicitProvider && sel.Weight.Provider != "local" {
		return weightSource{}, false
	}
	// sel.Weight can already carry a public artifact's inferred revision.
	// Only the spec's own declaration constrains an explicitly chosen root.
	var mirror weightSource
	for _, source := range SpecWeightSources(sel.Spec) {
		if !LocalRankCandidate(source, root, managed) {
			continue
		}
		if source.Provider == sel.Weight.Provider {
			return source, true
		}
		if !sel.ExplicitProvider && mirror.RepoID == "" {
			mirror = source
		}
	}
	return mirror, mirror.RepoID != ""
}

// Only an observation from the files can identify a local copy. A template's
// revision can rule a copy out, but cannot establish what is on disk.
type localRankWeights struct {
	root             *store.Model
	declaration      weightSource
	observedRevision string
	files            []store.ModelFile
	locations        *store.ModelSourceSnapshot
	nodeUUIDs        map[uint]string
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

// inspectLocalRanks is create-only: /evaluate must not call model.inspect_dir.
// Every copy the controller can use must have the same layout and sizes. A
// plain directory name never certifies a rank, version or complete group.
func (c *createState) inspectLocalRanks() error {
	plan := c.selection.localRanks
	if plan == nil {
		return nil
	}
	for i, file := range plan.files {
		path, err := plan.hostPath(file, len(c.selection.RankWeights))
		if err != nil {
			return err
		}
		in, err := c.inspectRankSource(file, plan.nodeUUIDs[file.NodeID], path)
		if err != nil {
			return err
		}
		if err := c.selection.checkRankInspection(i, path, in); err != nil {
			return err
		}
	}
	return nil
}

func (sel *templateSelection) checkRankInspection(index int, path string, in modelmetadata.DirInspection) error {
	plan, weights := sel.localRanks, sel.RankWeights
	file := plan.files[index]
	params := plan.sourceParams(file)
	if finding := in.RankFinding; finding != nil {
		return sel.invalidRankFinding(*finding, params)
	}
	// A task may be unknown for preconverted weights. Other findings
	// (for example an unreadable companion) do not certify a safe split.
	for _, finding := range in.Findings {
		if finding.Check != "unknown_task" {
			return sel.invalidRankFinding(finding, params)
		}
	}
	if in.Path != path || !in.HasDeclaredFiles() || len(in.RankDirectories) != len(weights) {
		params["actual_count"] = len(in.RankDirectories)
		return plan.invalid(len(weights), "incomplete_local_ranks", params)
	}
	for _, rev := range []string{file.Revision, in.RankRevision} {
		if rev == "" || rev == "local" {
			continue
		}
		for _, expected := range []string{plan.declaration.Revision, plan.root.Revision, plan.observedRevision} {
			if localRevisionConflict(plan.declaration.Provider, expected, rev) {
				return plan.invalid(len(weights), "revision_conflict", params)
			}
		}
		if isRankCommit(rev) {
			plan.observedRevision = strings.ToLower(rev)
		}
	}
	for rank, dir := range in.RankDirectories {
		weight := &weights[rank]
		if dir.Rank != rank || dir.Subfolder != weight.Subfolder || dir.SizeBytes <= 0 {
			params["rank"], params["actual_rank"] = rank, dir.Rank
			return plan.invalid(len(weights), "wrong_rank_directory", params)
		}
		if (index > 0 || weight.StoreModelID != plan.root.ID) && weight.LocalBytes != dir.SizeBytes {
			params["rank"], params["expected_bytes"], params["actual_bytes"] = rank, weight.LocalBytes, dir.SizeBytes
			if index > 0 {
				params["compared_with"] = plan.sourceParams(plan.files[0])
			}
			return plan.invalid(len(weights), "rank_size_changed", params)
		}
		weight.LocalBytes = dir.SizeBytes
		sel.pendingRankModels[rank].WeightBytes = dir.SizeBytes
	}
	return nil
}

// Keep the check and the numbered shard without passing a node's paths or
// marker contents to the caller.
func (sel *templateSelection) invalidRankFinding(finding modelmetadata.Finding, params map[string]any) error {
	params["check"] = finding.Check
	child, _, _ := strings.Cut(finding.Path, "/")
	for _, w := range sel.RankWeights {
		if child == w.Subfolder {
			params["rank"] = w.Rank
			break
		}
	}
	reason := "directory_findings"
	if finding.Check == modelmetadata.CheckRankRevisionConflict {
		reason = "revision_conflict"
	}
	return sel.localRanks.invalid(len(sel.RankWeights), reason, params)
}

func (c *createState) inspectRankSource(file store.ModelFile, nodeUUID, path string) (modelmetadata.DirInspection, error) {
	var in modelmetadata.DirInspection
	params := map[string]any{"model_id": file.ModelID, "node": nodeUUID, "storage_id": file.StorageID}
	if c.s.d.CallNode == nil {
		return in, conflict(productError(messages.ErrorModelSourceUnavailable, "local directory inspection is unavailable", params))
	}
	// Match the original local registration: a node-local directory may be
	// outside the default storage path. The agent checks shared boundaries.
	raw, err := c.s.d.CallNode(c.ctx, nodeUUID, proto.RPCModelInspectDir, map[string]any{"path": path, "local_registration": true})
	if errors.Is(err, proto.ErrRPCUnknownMethod) {
		return in, conflict(wrapProductError(messages.ErrorAgentUpgradeRequired, "upgrade the agent to inspect local weights", params, err))
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return in, err
	}
	if err == nil {
		err = json.Unmarshal(raw, &in)
	}
	if err != nil {
		return in, conflict(wrapProductError(messages.ErrorModelSourceUnavailable, "the local weight directory could not be inspected", params, err))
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
	spec.LocalRanks = &store.LocalRankPlan{Root: plan.root, Files: plan.files, ObservedRevision: plan.observedRevision}
	for _, w := range c.selection.RankWeights {
		m := c.selection.pendingRankModels[w.Rank]
		if w.Rank == 0 {
			m = c.model
		}
		if m.ID == plan.root.ID {
			m.ID = 0
		}
		spec.LocalRanks.Models = append(spec.LocalRanks.Models, m)
	}
	spec.ModelID = c.model.ID
}
