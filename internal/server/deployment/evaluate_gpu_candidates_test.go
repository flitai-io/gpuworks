package deployment

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestEvaluateUnnamedTemplateDoesNotLockOutAlternativeGPUsOnMixedNode(t *testing.T) {
	st := newAcquisitionStore(t)
	if _, err := st.RegisterNode("mixed-oam", store.HashToken("mixed-oam"), "mixed-oam"); err != nil {
		t.Fatal(err)
	}
	ok := true
	const splitPF = "0000:a5:00.0"
	if err := st.UpdateNodeStatus("mixed-oam", proto.NodeStatus{
		GPUProbeOK: &ok,
		Sys: proto.SysInfo{
			Hostname:      "mixed-oam",
			OS:            "linux",
			Arch:          "amd64",
			GPUVendor:     accelerator.VendorKunlunxin,
			Framework:     "xre",
			RuntimeDriver: accelerator.RuntimeDocker,
		},
		GPUs: []proto.GPUInfo{
			{
				Index:            0,
				UUID:             "XPU-WHOLE-0",
				Name:             "P800 OAM",
				Vendor:           accelerator.VendorKunlunxin,
				ArchID:           "kl3",
				PCIeBDF:          "0000:03:00.0",
				MemoryTotalBytes: 96 << 30,
				Healthy:          true,
			},
			{
				Index:            1,
				UUID:             "XPU-PF-SPLIT",
				Name:             "P800 OAM",
				Vendor:           accelerator.VendorKunlunxin,
				ArchID:           "kl3",
				PCIeBDF:          splitPF,
				Ownership:        accelerator.CardHeldElsewhere,
				MemoryTotalBytes: 96 << 30,
			},
			{
				Index:               2,
				UUID:                "XPU-VF-1",
				Name:                "P800 OAM VF",
				Vendor:              accelerator.VendorKunlunxin,
				ArchID:              "kl3",
				PCIeBDF:             "0000:a5:00.1",
				PhysicalFunctionBDF: splitPF,
				MemoryTotalBytes:    24 << 30,
				Healthy:             true,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	fixture := deploymentFlatFixture()
	fixture.ModelID = "Qwen/Qwen3-0.6B"
	fixture.Unsupported = ""
	wholeSpec := fixture.Specs[0]
	wholeSpec.Name = "p800-oam-whole"
	wholeSpec.GPUs = `{"vendor":"kunlunxin","name":"^P800 OAM$","arch_id":"kl3"}`
	wholeSpec.Engine = "vllm"
	wholeSpec.Image = "gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r3"
	wholeSpec.WeightBytes = 2 << 30
	wholeSpec.RuntimeWeightBytes = 2 << 30

	vfSpec := wholeSpec
	vfSpec.Name = "p800-oam-vf24"
	vfSpec.GPUs = `{"vendor":"kunlunxin","name":"^P800 OAM VF$","arch_id":"kl3"}`

	fixture.Specs = []store.InferenceSpecRow{wholeSpec, vfSpec}
	if err := st.ReconcileInferenceCatalog([]store.InferenceModel{fixture}); err != nil {
		t.Fatal(err)
	}
	model, err := st.InferenceModelByModelID(fixture.ModelID)
	if err != nil {
		t.Fatal(err)
	}

	svc := New(Deps{Store: st})

	candidateByIndex := func(t *testing.T, resp dto.EvaluateResponse, idx int) dto.GPUCandidate {
		t.Helper()
		if resp.GPUCandidates == nil {
			t.Fatalf("expected gpu_candidates in evaluate response, got nil (errors=%+v)", resp.Errors)
		}
		for _, item := range resp.GPUCandidates.Items {
			if item.Index == idx {
				return item
			}
		}
		t.Fatalf("gpu candidate %d not found in %+v", idx, resp.GPUCandidates.Items)
		return dto.GPUCandidate{}
	}

	// Unnamed/automatic template selection pins card 0 (auto-selecting wholeSpec),
	// but must NOT mark alternative GPU 2 (the VF) as chip_mismatch.
	autoResp, err := svc.Evaluate(t.Context(), store.DefaultTenantID, dto.EvaluateRequest{
		DeployRequest: dto.DeployRequest{
			Name:       "auto-mixed",
			TemplateID: model.ID,
			NodeUUID:   "mixed-oam",
			Placement:  &placement.Document{GPUs: []int{0}},
		},
	})
	if err != nil {
		t.Fatalf("automatic evaluate failed: %v", err)
	}
	altAuto := candidateByIndex(t, autoResp, 2)
	if altAuto.Reason != nil && altAuto.Reason.Code == ReasonChipMismatch {
		t.Fatalf("automatic template selection locked out alternative GPU 2 with chip_mismatch: %+v", altAuto)
	}

	// An explicitly named spec stays fixed and MUST mark incompatible GPU 2 as chip_mismatch.
	namedResp, err := svc.Evaluate(t.Context(), store.DefaultTenantID, dto.EvaluateRequest{
		DeployRequest: dto.DeployRequest{
			Name:             "named-mixed",
			TemplateID:       model.ID,
			TemplateSpecName: wholeSpec.Name,
			NodeUUID:         "mixed-oam",
			Placement:        &placement.Document{GPUs: []int{0}},
		},
	})
	if err != nil {
		t.Fatalf("named evaluate failed: %v", err)
	}
	altNamed := candidateByIndex(t, namedResp, 2)
	if altNamed.Reason == nil || altNamed.Reason.Code != ReasonChipMismatch {
		t.Fatalf("named spec did not mark incompatible GPU 2 with chip_mismatch: %+v", altNamed)
	}
}
