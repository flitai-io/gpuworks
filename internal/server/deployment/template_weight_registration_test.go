package deployment

import (
	"context"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/seed"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// What the deploy form does with every source of every built-in template:
// register it exactly as the template declares it, find it again among the
// models the template offers, and deploy the template with it. A source that
// registers as a model its own template refuses leaves the form with no way
// to deploy at all.
func TestEveryBuiltinWeightSourceRegistersAsAModelItsTemplateAccepts(t *testing.T) {
	catalog, err := seed.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := inferencecatalog.ToFlatStoreModels(catalog)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(memdb.DSN(t, "builtin_weight_registration"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.ReconcileInferenceCatalog(rows); err != nil {
		t.Fatal(err)
	}
	h, registrar := New(Deps{Store: st}), NewModelRegistrar(st, nil, nil)
	const nnodes = 4
	registered, rankScoped := 0, 0
	for _, row := range rows {
		template, err := st.InferenceModelByModelID(row.ModelID)
		if err != nil {
			t.Fatal(err)
		}
		for i := range template.Specs {
			spec := &template.Specs[i]
			for _, source := range SpecWeightSources(spec) {
				if source.Provider != "huggingface" && source.Provider != "modelscope" {
					continue
				}
				name := row.ModelID + "/" + spec.Name + " " + source.Provider
				model, _, err := registrar.Quick(QuickModel{Source: source.Provider, SourceID: source.RepoID, Revision: source.Revision, ArtifactSubfolder: source.Subfolder})
				if err != nil {
					t.Errorf("%s: register: %v", name, err)
					continue
				}
				registered++
				if !TemplateWeightOffersModel(source, model) {
					t.Errorf("%s: registered as subfolder %q, which the template does not offer", name, model.ArtifactSubfolder)
				}
				selection := templateSelection{Model: template, Spec: spec, Weight: source, WeightRanks: nnodes, previewWeights: true}
				if _, err := h.resolveDeploymentModelFromTemplate(context.Background(), model.ID, &selection, template.ID); err != nil {
					t.Errorf("%s: deploy with the registered model: %v", name, err)
					continue
				}
				if deploy.RankScopedSubfolder(source.Subfolder) {
					rankScoped++
					if len(selection.RankWeights) != nnodes {
						t.Errorf("%s: %d rank artifacts, want %d", name, len(selection.RankWeights), nnodes)
					}
				}
			}
		}
	}
	if registered == 0 || rankScoped == 0 {
		t.Fatalf("checked %d sources, %d rank-scoped; want both", registered, rankScoped)
	}
}

// A rank-scoped source registers as rank 0's artifact, under either spelling
// of the variable, and registering it again answers the same model.
func TestQuickRegistersARankScopedSourceAsRankZero(t *testing.T) {
	st, _, _ := rankScopedTemplate(t, "quick_rank_scoped")
	registrar := NewModelRegistrar(st, nil, nil)
	var first uint
	for i, subfolder := range []string{"rank${GPUWORKS_NODE_RANK}", "rank${NODE_RANK}", "rank0"} {
		model, created, err := registrar.Quick(QuickModel{Source: "modelscope", SourceID: "Acme/Deploy-TP3", Revision: "r1", ArtifactSubfolder: subfolder})
		if err != nil || model.ArtifactSubfolder != "rank0" || created != (i == 0) {
			t.Fatalf("%s registered as %+v created=%t err=%v, want rank0 once", subfolder, model, created, err)
		}
		if i == 0 {
			first = model.ID
		} else if model.ID != first {
			t.Fatalf("%s registered model %d, want %d again", subfolder, model.ID, first)
		}
	}
	if _, _, err := registrar.Quick(QuickModel{Source: "modelscope", SourceID: "Acme/Deploy-TP3", ArtifactSubfolder: "x${GPUWORKS_MASTER_ADDR}"}); !containsProductCode(err, messages.ErrorFieldInvalid) {
		t.Fatalf("another variable in the subfolder = %v, want %s", err, messages.ErrorFieldInvalid)
	}
}

// A model of the template's repository at a subfolder no rank reads (the
// unexpanded one earlier versions registered, the whole repository, another
// rank's local directory) is refused for its subfolder; another repository
// or revision still is another model.
func TestRankScopedTemplateNamesTheSubfolderItRefuses(t *testing.T) {
	st, h, templateID := rankScopedTemplate(t, "rank_scoped_subfolder_refusal")
	for _, tc := range []struct{ source, repo, revision, subfolder, want string }{
		// A complete local directory is a candidate: what it lacks here is a copy.
		{"local", "Acme/Deploy-TP3", "local", "", messages.ErrorModelSourceUnavailable},
		{"local", "Acme/Deploy-TP3", "local", "rank1", messages.ErrorRankWeightsModelNotRankZero},
		{"modelscope", "Acme/Deploy-TP3", "r1", "rank${NODE_RANK}", messages.ErrorRankWeightsModelNotRankZero},
		{"modelscope", "Acme/Deploy-TP3", "r1", "", messages.ErrorRankWeightsModelNotRankZero},
		{"modelscope", "Acme/Deploy-TP3", "r0", "rank0", messages.ErrorTemplateModelMismatch},
		{"modelscope", "Acme/Other", "r1", "rank0", messages.ErrorTemplateModelMismatch},
	} {
		model, err := st.UpsertModel(&store.Model{Source: tc.source, SourceID: tc.repo, Revision: tc.revision, ArtifactSubfolder: tc.subfolder, Name: "m"})
		if err != nil {
			t.Fatal(err)
		}
		req := dto.DeployRequest{TemplateID: templateID, TemplateSpecName: "fp8-balanced", NNodes: 3}
		selection, err := h.applyTemplateDefaults(&req, templateHardware{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.resolveDeploymentModelFromTemplate(context.Background(), model.ID, &selection, templateID); !containsProductCode(err, tc.want) {
			t.Errorf("%s %s@%s/%s = %v, want %s", tc.source, tc.repo, tc.revision, tc.subfolder, err, tc.want)
		}
	}
}
