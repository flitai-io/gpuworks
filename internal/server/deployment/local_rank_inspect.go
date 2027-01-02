package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/pkg/model/modelmetadata"
	"gpuworks.ai/gpuworks/pkg/modelrepo"
)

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
	return c.retireStaleRanks()
}

// retireStaleRanks handles a directory replaced in place since its ranks were
// bound. The old generation is forgotten and every rank is planned as new, or
// the create is refused while a deployment still reads it.
func (c *createState) retireStaleRanks() error {
	plan, weights := c.selection.localRanks, c.selection.RankWeights
	sizes := make(map[string]int64, len(weights))
	for _, w := range weights {
		sizes[w.Subfolder] = w.LocalBytes
	}
	retired, err := c.s.d.Store.RetireStaleLocalRanks(plan.root.ID, plan.observedRevision, sizes)
	if errors.Is(err, store.ErrLocalRanksInUse) {
		return conflict(wrapProductError(messages.ErrorLocalRankSourceChanged, "the local directory changed while deployments still use its earlier shards", map[string]any{"model_id": plan.root.ID}, err))
	}
	if containsProductCode(err, messages.ErrorModelTransferActive) {
		return conflict(err)
	}
	if err != nil {
		return CreateRowError(err)
	}
	if retired {
		for i := range weights {
			weights[i].StoreModelID = plan.root.ID
			c.selection.pendingRankModels[weights[i].Rank].ID = plan.root.ID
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
		if commit, ok := modelrepo.FullCommit(rev); ok {
			plan.observedRevision = commit
		}
	}
	for rank, dir := range in.RankDirectories {
		weight := &weights[rank]
		if dir.Rank != rank || dir.Subfolder != weight.Subfolder || dir.SizeBytes <= 0 {
			params["rank"], params["actual_rank"] = rank, dir.Rank
			return plan.invalid(len(weights), "wrong_rank_directory", params)
		}
		// The first copy states the sizes; the others must agree with it.
		if index > 0 && weight.LocalBytes != dir.SizeBytes {
			params["rank"], params["expected_bytes"], params["actual_bytes"] = rank, weight.LocalBytes, dir.SizeBytes
			params["compared_with"] = plan.sourceParams(plan.files[0])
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
