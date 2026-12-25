package seed

import (
	"context"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

func TestBuiltinQwen4MetaXMXC550Profiles(t *testing.T) {
	wantSpecs := []struct {
		name    string
		quant   string
		memUtil string
		memMiB  int64
	}{
		{name: "w8a8-vllm-metax-mxc550", quant: "w8a8", memUtil: "0.93", memMiB: 61000},
		{name: "w4a8-vllm-metax-mxc550", quant: "w4a8", memUtil: "0.88", memMiB: 57500},
	}

	for _, want := range wantSpecs {
		t.Run(want.name, func(t *testing.T) {
			_, spec := catalogSpec(t, "qwen/qwen4-35b-a3b", want.name)
			if spec.Engine != "vllm" {
				t.Errorf("engine = %q, want vllm", spec.Engine)
			}
			if spec.Weights.Quantization != want.quant {
				t.Errorf("quantization = %q, want %q", spec.Weights.Quantization, want.quant)
			}
			if !strings.HasSuffix(spec.Image, ":maca3.9.0-vllm0.32.0-r1") {
				t.Errorf("image = %q, want maca3.9.0-vllm0.32.0-r1", spec.Image)
			}
			if len(spec.ImageSources) == 0 {
				t.Errorf("uncatalogued runner image %s must declare public image_sources", spec.Image)
			}
			if !slices.Equal(spec.Entrypoint, []string{"/opt/conda/bin/vllm", "serve"}) {
				t.Errorf("entrypoint = %v, want [/opt/conda/bin/vllm serve]", spec.Entrypoint)
			}
			// Card selection env belongs solely to the agent's device grant.
			for _, forbidden := range []string{"MACA_VISIBLE_DEVICES", "CUDA_VISIBLE_DEVICES"} {
				if _, ok := spec.Env[forbidden]; ok {
					t.Errorf("spec env must not set %s", forbidden)
				}
			}
			if spec.Env["METAX_W8A8_LMHEAD"] != "1" {
				t.Errorf("expected METAX_W8A8_LMHEAD=1 in spec env")
			}
			if !slices.Contains(spec.Args, want.memUtil) {
				t.Errorf("args missing gpu-memory-utilization %s: %v", want.memUtil, spec.Args)
			}

			// Hardware predicate matches both normalized and branded MXC550 names, rejects others.
			if spec.GPUs.Vendor != accelerator.VendorMetaX {
				t.Fatalf("gpus = %+v, want vendor=%s", spec.GPUs, accelerator.VendorMetaX)
			}
			pred := chipmatch.Predicate{
				Vendor: spec.GPUs.Vendor,
				CC:     spec.GPUs.CC,
				Name:   spec.GPUs.Name,
				ArchID: spec.GPUs.ArchID,
			}
			for _, tc := range []struct {
				vendor string
				card   string
				match  bool
			}{
				{accelerator.VendorMetaX, "MXC550", true},
				{accelerator.VendorMetaX, "MetaX MXC550", true},
				{accelerator.VendorMetaX, "MXC500", false},
				{accelerator.VendorNVIDIA, "MXC550", false},
			} {
				gpu := chipmatch.ReportedGPU(accelerator.NormalizeGPUName(tc.card), tc.vendor, "", "")
				if got := chipmatch.Evaluate(gpu, pred).Matched; got != tc.match {
					t.Errorf("chipmatch(%s, %s) = %v, want %v", tc.vendor, tc.card, got, tc.match)
				}
			}

			// Placement resolver accepts 1x 64 GiB MXC550 and rejects multi-card or smaller memory.
			res, err := placement.Resolve(context.Background(), spec.Placement.Resolver, placement.GPU{
				Count:        1,
				NNodes:       1,
				Vendor:       accelerator.VendorMetaX,
				Names:        []string{"MXC550"},
				MemoriesGiB:  []float64{64},
				MinMemoryGiB: 64,
			})
			if err != nil {
				t.Fatalf("placement(1x64GiB) error: %v", err)
			}
			if res.Reason != "" {
				t.Fatalf("placement(1x64GiB) rejected: %s", res.Reason)
			}
			if res.GPUMemoryMiBPerDevice != want.memMiB {
				t.Errorf("gpu_memory_mib_per_device = %d, want %d", res.GPUMemoryMiBPerDevice, want.memMiB)
			}

			for _, bad := range []struct {
				count, nnodes int
				memGiB        float64
			}{
				{count: 2, nnodes: 1, memGiB: 64},
				{count: 1, nnodes: 2, memGiB: 64},
				{count: 1, nnodes: 1, memGiB: 48},
			} {
				names := make([]string, bad.count)
				mems := make([]float64, bad.count)
				for i := range names {
					names[i], mems[i] = "MXC550", bad.memGiB
				}
				r, err := placement.Resolve(context.Background(), spec.Placement.Resolver, placement.GPU{
					Count:        bad.count,
					NNodes:       bad.nnodes,
					Vendor:       accelerator.VendorMetaX,
					Names:        names,
					MemoriesGiB:  mems,
					MinMemoryGiB: bad.memGiB,
				})
				if err != nil {
					t.Fatalf("placement(%+v) error: %v", bad, err)
				}
				if r.Reason == "" {
					t.Errorf("placement(%+v) unexpectedly accepted", bad)
				}
			}
		})
	}
}
