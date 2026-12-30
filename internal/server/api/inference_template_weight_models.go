package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// listTemplateWeightModels answers which registered models serve a spec's
// declared weight sources (GET /inference-templates/weight-models
// ?template_id=&spec_source=&spec_name=). The deploy form asks it as soon as
// a spec is chosen, before any evaluation, to offer the matching models and
// to know which one a choice of a declared source reuses. Rank-scoped sources
// offer rank zero itself and, for unmanaged specs, registered local roots
// whose layout create will verify before splitting.
func (a *apiHandlers) listTemplateWeightModels(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	templateID, err := strconv.ParseUint(strings.TrimSpace(query.Get("template_id")), 10, 64)
	specSource, specName := strings.TrimSpace(query.Get("spec_source")), strings.TrimSpace(query.Get("spec_name"))
	if err != nil || templateID == 0 || specSource == "" || specName == "" {
		writeProductError(w, http.StatusBadRequest, ErrorTemplateWeightModelsQueryInvalid, "template_id, spec_source and spec_name are required", nil)
		return
	}
	selection, err := a.inTenant(r).VisibleWeightSources(r.Context(), a.deploymentCaller(r).Account, uint(templateID), specSource, specName)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	sources, err := inferencecatalog.DecodeWeightSources(selection.Sources)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	candidates, err := a.d.Store.ModelArtifactsBySourceIDs(deployment.WeightSourceRepoIDs(sources)...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := dto.TemplateWeightModels{Models: []dto.ModelListItem{}, Sources: make([]dto.TemplateWeightMatch, 0, len(sources))}
	serving := map[uint]bool{}
	for _, source := range sources {
		match := dto.TemplateWeightMatch{Provider: source.Provider, RepoID: source.RepoID, Revision: source.Revision, Subfolder: source.Subfolder}
		if primary := deploy.ExpandRankSubfolder(source.Subfolder, 0); primary != source.Subfolder {
			match.RegistrationSubfolder = primary
		}
		// A local root can be explicitly selected, but cannot stand in for
		// a public source or claim that an unchecked rank is already ready.
		if !selection.Managed {
			for i := range candidates {
				if deployment.LocalRankCandidate(source, &candidates[i]) {
					serving[candidates[i].ID] = true
				}
			}
		}
		for _, candidate := range offeredWeightModels(source, candidates) {
			serving[candidate.ID] = true
			if match.ReuseModelID == 0 && strings.EqualFold(strings.TrimSpace(candidate.Source), strings.TrimSpace(source.Provider)) {
				match.ReuseModelID = candidate.ID
			}
		}
		out.Sources = append(out.Sources, match)
	}
	for i := range candidates {
		if !serving[candidates[i].ID] {
			continue
		}
		model, err := a.d.Store.GetModel(candidates[i].ID)
		if err != nil {
			continue // deleted since the lookup
		}
		row := a.modelDTO(model, true)
		presence := modelPresenceSummary(row)
		row.README, row.Nodes, row.Storages = "", nil, nil
		out.Models = append(out.Models, dto.ModelListItem{Model: row, Presence: presence})
	}
	writeJSON(w, http.StatusOK, out)
}

// offeredWeightModels is the registered models among candidates (newest
// first, as store.ModelArtifactsBySourceIDs reads them) that the deploy form
// offers for source: deployment.TemplateWeightOffersModel. The deploy form's
// model choices and the template list's master state both read it.
func offeredWeightModels(source inferencecatalog.WeightSource, candidates []store.Model) []*store.Model {
	var offered []*store.Model
	for i := range candidates {
		if deployment.TemplateWeightOffersModel(source, &candidates[i]) {
			offered = append(offered, &candidates[i])
		}
	}
	return offered
}
