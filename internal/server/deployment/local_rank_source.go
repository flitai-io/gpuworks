// A complete local directory holding every rank of a pre-split group can
// serve a rank-scoped template (ADR 0076). The work is split by phase:
// local_rank_source.go decides which registrations may be chosen,
// local_rank_plan.go resolves the ranks without writing or asking a node,
// local_rank_inspect.go asks the nodes at create and checks what they hold,
// and the store binds the result with the deployment (model_rank_bind.go).

package deployment

import (
	"strings"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// LocalRankCandidate allows a user to select a registered directory for a
// rank-scoped, unmanaged template. Only create can qualify the individual
// directories as artifacts by checking the source node (ADR 0076).
func LocalRankCandidate(source inferencecatalog.WeightSource, model *store.Model, managed bool) bool {
	return !managed && model != nil && model.IsLocalDirectory() &&
		deploy.RankScopedSubfolder(source.Subfolder) && !strings.ContainsAny(source.Subfolder, `/\`) &&
		source.RepoID != "" &&
		strings.EqualFold(model.SourceID, source.RepoID) &&
		!localRevisionConflict(source.Provider, source.Revision, model.Revision)
}

// localRankSource selects the declaration that actually names the chosen
// directory. Another mirror may have a different repository or revision.
func (sel *templateSelection) localRankSource(root *store.Model, managed bool) (weightSource, bool) {
	if !sel.rankScoped() {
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
