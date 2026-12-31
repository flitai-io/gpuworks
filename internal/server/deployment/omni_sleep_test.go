package deployment

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Evaluate runs launch preflight in finish() and must report the Omni >=0.34
// global sleep refusal on the "sleepable" field before host-backing errors.
func TestEvaluateFinishReportsOmniGlobalSleepOnSleepableField(t *testing.T) {
	const image = "registry.example/gpuworks-runner:custom-omni-034"
	for _, tc := range []struct {
		name      string
		extraArgs string
		sleepable bool
	}{
		{name: "sleepable switch preempts host backing", extraArgs: "--omni", sleepable: true},
		{name: "explicit global sleep flag", extraArgs: "--omni --enable-sleep-mode", sleepable: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, req := dgpuPreflightRig(t, "omni_sleep_"+tc.name, 1, "vllm", image, `[]`, accelerator.VendorNVIDIA)
			if _, err := s.d.Store.UpsertImage(&store.Image{
				ImageRef: image, Engine: "vllm", EngineVersion: "0.34.0",
				Framework: "cuda", FrameworkVersion: "13.0", Arch: "amd64",
				Source: "official", Enabled: true, VLLMOmni: new(true),
			}); err != nil {
				t.Fatal(err)
			}
			// Give the node intentionally small host RAM (8 GiB for a 24 GiB GPU)
			// so CheckEditSleepHostBacking would also fail if it ran first.
			if err := s.d.Store.UpdateNodeStatus("dgpu-node", proto.NodeStatus{
				Sys: proto.SysInfo{
					Hostname: "dgpu-node", Arch: "amd64", GPUVendor: "nvidia",
					Framework: "cuda", FrameworkVersion: "13.0", RuntimeDriver: "docker",
					MemTotalKB: 8 << 20, MemAvailKB: 8 << 20,
				},
				GPUs: []proto.GPUInfo{{
					Index: 0, UUID: "GPU-OMNI-0", Name: "NVIDIA RTX 4090",
					Vendor: "nvidia", ArchID: "sm_89", ComputeCapability: "8.9",
					MemoryTotalBytes: 24 << 30, Healthy: true,
				}},
			}); err != nil {
				t.Fatal(err)
			}
			req.NodeUUID = "dgpu-node"
			req.TemplateID, req.TemplateSpecName, req.TemplateSpecSource = 0, "", ""
			req.Engine, req.Image, req.VRAMLimitGiB = "vllm", image, 0
			req.ExtraArgs = tc.extraArgs
			req.Sleepable = tc.sleepable

			resp, err := s.Evaluate(t.Context(), store.DefaultTenantID, dto.EvaluateRequest{DeployRequest: req})
			if err != nil {
				t.Fatalf("evaluate returned error: %v", err)
			}
			if resp.OK {
				t.Fatalf("expected evaluate to refuse Omni global sleep, got OK")
			}
			if !slices.ContainsFunc(resp.Errors, func(fe dto.FieldError) bool {
				return fe.Field == "sleepable" && fe.Code == messages.ErrorVLLMOmniGlobalSleep
			}) {
				t.Fatalf("want VLLM_OMNI_GLOBAL_SLEEP_UNSUPPORTED on field \"sleepable\", got errors=%+v", resp.Errors)
			}
		})
	}
}
