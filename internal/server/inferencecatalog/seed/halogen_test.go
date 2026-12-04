package seed

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

func TestHalogenSingleGPURecipes(t *testing.T) {
	for _, tc := range []struct {
		model, spec      string
		reserveMiB       int64
		storage, runtime int64
	}{
		{"halogen-qwen3.8-27b-ht4", "ht4-halogen-0.21.0-gfx1151-32k-throughput", 32768, 14730913406, 0},
		{"halogen-inkling-2-mini", "hgn-halogen-0.20.7-inkling-preview-gfx1151", 49152, 18671999856, 18645538176},
		{"halogen-qwen3.8-flash-next", "hgn-halogen-0.21.0-flash-next-gfx1151", 98304, 310081328969, 69073871712},
	} {
		t.Run(tc.model, func(t *testing.T) {
			_, spec := catalogSpec(t, "peonist-ai/"+tc.model, tc.spec)
			if spec.WeightBytes != tc.storage || spec.RuntimeWeightBytes != tc.runtime {
				t.Errorf("download/runtime bytes = %d/%d, want %d/%d", spec.WeightBytes, spec.RuntimeWeightBytes, tc.storage, tc.runtime)
			}
			if spec.Placement == nil || !spec.Placement.DockerBridge {
				t.Fatal("Halogen needs an isolated Docker network for its fixed internal port")
			}
			predicate := chipmatch.Predicate{Vendor: spec.GPUs.Vendor, ArchID: spec.GPUs.ArchID, CC: spec.GPUs.CC, Name: spec.GPUs.Name}
			for _, arch := range []string{"gfx1151", "gfx1100", "gfx942", ""} {
				gpu := chipmatch.GPU{Vendor: "amd", ArchID: arch}
				if got := chipmatch.Evaluate(gpu, predicate).Matched; got != (arch == "gfx1151") {
					t.Errorf("AMD %q matched = %v", arch, got)
				}
			}
			for _, gpu := range []placement.GPU{{Count: 1, NNodes: 1}, {Count: 2, NNodes: 1}, {Count: 1, NNodes: 2}} {
				res, err := placement.Resolve(context.Background(), spec.Placement.Resolver, gpu)
				if err != nil {
					t.Fatal(err)
				}
				if gpu.Count == 1 && gpu.NNodes == 1 {
					if res.Reason != "" || res.GPUMemoryMiBPerDevice != tc.reserveMiB {
						t.Errorf("single GPU placement = %+v, want %d MiB", res, tc.reserveMiB)
					}
				} else if res.Reason == "" {
					t.Errorf("unexpectedly admitted %d GPU(s) per node on %d node(s)", gpu.Count, gpu.NNodes)
				}
			}
		})
	}
}

func TestHalogenInklingImageInputRejectsMissingAndCorruptVisionTower(t *testing.T) {
	_, spec := catalogSpec(t, "peonist-ai/halogen-inkling-2-mini", "hgn-halogen-0.20.7-inkling-preview-gfx1151")
	tower := filepath.Join(t.TempDir(), "inkling2-mini-vision.hgn")
	t.Setenv("HALOGEN_INK_VISION", tower)
	check := func() {
		t.Helper()
		out, err := exec.Command("sh", "-c", spec.PreStartScript).CombinedOutput()
		if err == nil || !strings.Contains(string(out), tower) {
			t.Fatalf("pre-start = %v, %q; want failure naming %s", err, out, tower)
		}
	}
	check()
	if err := os.WriteFile(tower, []byte("HGN1"), 0o600); err != nil {
		t.Fatal(err)
	}
	check()
}
