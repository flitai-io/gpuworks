package api

import "github.com/go-chi/chi/v5"

func (a *apiHandlers) inferenceTemplateRoutes(r chi.Router) {
	r.Get("/inference-templates", a.listInferenceTemplates)
	r.Get("/inference-templates/index", a.listInferenceTemplateIndex)
	r.Get("/inference-templates/channels", a.templateChannels)
	r.Get("/inference-templates/channels/{channel}", a.listOnlineTemplates)
	r.Get("/inference-templates/channels/{channel}/spec", a.onlineTemplateDetail)
	r.Post("/inference-templates/channels/{channel}", a.importOnlineTemplate)
	r.Get("/inference-templates/export", a.exportTemplate)
	r.Get("/inference-templates/nightly", a.listOnlineTemplates)
	r.Post("/inference-templates/nightly", a.importOnlineTemplate)
	r.Get("/inference-templates/organizations", a.listInferenceTemplateOrganizations)
	r.Get("/inference-templates/chips", a.listTemplateChips)
	r.Get("/inference-templates/my-chips", a.listDetectedTemplateChips)
	r.Get("/inference-templates/schema", a.inferenceTemplateSchema)
	r.Get("/inference-templates/summary", a.summarizeInferenceTemplates)
	r.Get("/inference-templates/weight-models", a.listTemplateWeightModels)
	r.Get("/inference-templates/weight-source-probe", a.probeTemplateWeightSource)
	r.Get("/inference-templates/export/{digest}", a.exportInferenceTemplatePackage)
	r.Get("/inference-templates/model/*", a.getInferenceTemplate)
	r.Get("/inference-templates/yaml", a.inferenceTemplateYAML)
	r.Post("/inference-templates/clone", a.cloneInferenceTemplate)
	r.Post("/inference-templates/import", a.importInferenceTemplates)
	r.Post("/inference-templates/evaluate", a.evaluateInferenceTemplates)
	r.Delete("/inference-templates", a.deleteInferenceTemplate)
	r.Delete("/inference-templates/spec", a.deleteInferenceTemplateSpec)
	r.Post("/inference-templates/sync", a.syncInferenceTemplates)
	r.Post("/inference-templates/official", a.uploadOfficialInferenceCatalog)
}
