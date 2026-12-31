package planning

import (
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// storageModel is the model row whose files this launch's primary mount
// reads: the rank's own artifact for rank-scoped weights, the deployment's
// model otherwise. Disk admission and its explanation count this one.
func (in Input) storageModel() *store.Model {
	if in.WeightModel != nil {
		return in.WeightModel
	}
	return in.Model
}

// rankWeightModel is the artifact rank reads under rank-scoped weights
// (ADR 0076) and how many ranks the selection binds, or nil and zero for
// weights the same on every rank. The row is the deployment's model with the
// rank's identity: the ranks are one model. Local directories may differ
// in size. The snapshot carries each directory's measured bytes and
// the ID of the local root (zero for ordinary artifacts).
func rankWeightModel(selection deploy.CatalogSelection, model *store.Model, rank int) (*store.Model, int, uint) {
	if !selection.RankScoped() || model == nil {
		return nil, 0, 0
	}
	for _, weight := range selection.RankWeights {
		if weight.Rank != rank || weight.StoreModelID == 0 {
			continue
		}
		artifact := *model
		artifact.ID, artifact.ArtifactSubfolder = weight.StoreModelID, weight.Subfolder
		if weight.LocalRootID != 0 && weight.LocalBytes > 0 {
			artifact.WeightBytes = weight.LocalBytes
		}
		return &artifact, len(selection.RankWeights), weight.LocalRootID
	}
	return nil, len(selection.RankWeights), 0
}

// storageWeightBytes counts only the artifact the node would acquire.
func (in Input) storageWeightBytes() int64 {
	if m := in.storageModel(); m != nil && m.WeightBytes > 0 {
		return m.WeightBytes
	}
	return in.SpecWeightBytes
}

// An explicit runtime estimate takes precedence. Otherwise use the largest
// local shard for each rank, so a small rank zero cannot admit a larger peer.
func rankRuntimeWeightBytes(selection deploy.CatalogSelection) int64 {
	if selection.RuntimeWeightBytes > 0 {
		return selection.RuntimeWeightBytes
	}
	var largest int64
	for _, w := range selection.RankWeights {
		if w.LocalRootID != 0 {
			largest = max(largest, w.LocalBytes)
		}
	}
	return largest
}
