package deployment

import (
	"context"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
)

func TestQuickRegisterRankScopedTemplateStoresRankZeroArtifact(t *testing.T) {
	st, h, templateID := rankScopedTemplate(t, "quick_registers_rank_zero")
	registrar := NewModelRegistrar(st, nil, nil)
	model, created, err := registrar.Quick(QuickModel{
		Source:            "modelscope",
		SourceID:          "Acme/Deploy-TP3",
		Revision:          "r1",
		ArtifactSubfolder: "rank${GPUWORKS_NODE_RANK}",
		Name:              "Acme/Deploy-TP3",
	})
	if err != nil || !created {
		t.Fatalf("quick register = model %+v, created %v, err %v", model, created, err)
	}

	again, createdAgain, err := registrar.Quick(QuickModel{
		Source:            "modelscope",
		SourceID:          "Acme/Deploy-TP3",
		Revision:          "r1",
		ArtifactSubfolder: "rank${GPUWORKS_NODE_RANK}",
		Name:              "Acme/Deploy-TP3",
	})
	if err != nil || createdAgain || again.ID != model.ID {
		t.Fatalf("second quick register = model %+v, created %v, err %v; want model %d", again, createdAgain, err, model.ID)
	}

	req := dto.DeployRequest{TemplateID: templateID, TemplateSpecName: "fp8-balanced", NNodes: 3}
	selection, err := h.applyTemplateDefaults(&req, templateHardware{GPU: chipmatch.GPU{Name: "H100", Vendor: "nvidia", CC: 9.0}})
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := h.resolveDeploymentModelFromTemplate(context.Background(), model.ID, &selection, templateID)
	if err != nil {
		t.Fatalf("resolve quick-registered model: %v", err)
	}
	if model.ArtifactSubfolder != "rank0" || resolved.ID != model.ID || resolved.ArtifactSubfolder != "rank0" {
		t.Fatalf("resolved model = %+v, want quick-registered rank 0 model %d", resolved, model.ID)
	}
	if len(selection.RankWeights) != 3 || selection.RankWeights[0].StoreModelID != model.ID {
		t.Fatalf("rank weights = %+v, want three ranks with model %d as rank 0", selection.RankWeights, model.ID)
	}
	models, err := st.ListModels()
	if err != nil || len(models) != 3 {
		t.Fatalf("models = %d, err = %v; want rank 0 to rank 2", len(models), err)
	}
}
