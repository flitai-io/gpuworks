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

const hy41Model = "tencent/hy4.1-flash"

var hy41MayaSpecs = map[string]string{"maya-xs-8gb-nvidia": "Maya-XS-8GB", "maya-xs-nvidia": "Maya-XS"}

// Each spec downloads only the parts it reads, never the whole repository (619 GB
// with every size), and hands every mount to the adapter.
func TestHy41MayaSpecsDownloadOnlyTheirParts(t *testing.T) {
	for name, quant := range hy41MayaSpecs {
		_, spec := catalogSpec(t, hy41Model, name)
		args := strings.Join(spec.Args, " ")
		if !strings.Contains(args, "--quant "+quant+" ") || !strings.Contains(args, "--max-context ${MAYA_CONTEXT}") {
			t.Errorf("%s: args %q", name, args)
		}
		// The platform's health probe is a chat of its own on an engine that holds one
		// conversation: without parking, every probe throws the user's prompt cache away.
		if spec.Env["MAYA_HY4_SLOT_KEEP"] != "1" {
			t.Errorf("%s: env %v does not keep conversations across health probes", name, spec.Env)
		}
		if !spec.MemlockUnlimited || spec.StartTimeoutSec < 3600 {
			t.Errorf("%s: memlock_unlimited %v, start_timeout_sec %d", name, spec.MemlockUnlimited, spec.StartTimeoutSec)
		}
		// The drafter does not fit beside the model on 8 GB, so that spec leaves it out.
		want := []string{"trunk", "engram", "drafter", "vision"}
		if quant == "Maya-XS-8GB" {
			want = []string{"trunk", "engram", "vision"}
		}
		var have []string
		for _, component := range spec.Components {
			have = append(have, component.Name)
		}
		if !slices.Equal(have, want) {
			t.Fatalf("%s: components %v, want %v", name, have, want)
		}
		for _, component := range spec.Components {
			if !strings.Contains(args, component.MountPath) {
				t.Errorf("%s: %s is mounted at %s and not passed to the adapter", name, component.Name, component.MountPath)
			}
			if len(component.Weights.Sources) != 2 {
				t.Errorf("%s/%s: sources %+v, want ModelScope and Hugging Face", name, component.Name, component.Weights.Sources)
			}
			for _, source := range component.Weights.Sources {
				if source.Subfolder == "" || len(source.Revision) != 40 {
					t.Errorf("%s/%s: source %+v must name a subfolder and pin a commit", name, component.Name, source)
				}
			}
		}
	}
}

// The small layout takes any card of 8 GB or more, the standard one starts at 12 GB. The claim stays within the 90% the scheduler counts for this engine.
func TestHy41MayaSpecsSplitCardsByMemory(t *testing.T) {
	for _, tc := range []struct {
		gib             float64
		standardContext any
	}{
		{5.99, nil},
		{7.996, nil}, // RTX 4060: 8188 MiB
		{8, nil},
		{11, nil},             // RTX 2080 Ti
		{11.99, int64(65536)}, // RTX 4070: 12282 MiB
		{15.99, int64(262144)},
		{22, int64(262144)},
		{23.99, int64(262144)},
		{31.84, int64(262144)},
		{44.99, int64(262144)},
		{47.99, int64(262144)},
		{79.6, int64(262144)},
		{95.59, int64(262144)},
	} {
		for name := range hy41MayaSpecs {
			_, spec := catalogSpec(t, hy41Model, name)
			got, err := placement.Resolve(context.Background(), spec.Placement.Resolver,
				placement.GPU{Count: 1, NNodes: 1, Vendor: "nvidia", MinMemoryGiB: tc.gib})
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			want := tc.gib >= 11.9 || (name == "maya-xs-8gb-nvidia" && tc.gib >= 7.9)
			if (got.Reason == "") != want {
				t.Errorf("%s on %.2f GiB: %+v, want accepted = %v", name, tc.gib, got, want)
			}
			if got.Reason != "" {
				continue
			}
			if limit := 0.9 * tc.gib * 1024; float64(got.GPUMemoryMiBPerDevice) > limit {
				t.Errorf("%s claims %d MiB of a %.2f GiB card, over the %.0f MiB counted", name, got.GPUMemoryMiBPerDevice, tc.gib, limit)
			}
			context := any(int64(32768))
			if name == "maya-xs-nvidia" {
				context = tc.standardContext
			}
			if got.Variables["MAYA_CONTEXT"] != context {
				t.Errorf("%s on %.2f GiB: context %v, want %v", name, tc.gib, got.Variables["MAYA_CONTEXT"], context)
			}
		}
	}
}

func TestHy41MayaSpecsTakeEveryCompiledArchitecture(t *testing.T) {
	for name := range hy41MayaSpecs {
		_, spec := catalogSpec(t, hy41Model, name)
		predicate := chipmatch.Predicate{Vendor: spec.GPUs.Vendor, CC: spec.GPUs.CC, Name: spec.GPUs.Name}
		for _, tc := range []struct {
			raw, cc string
			want    bool
		}{
			{"Tesla P40", "6.1", false},
			{"Tesla V100-SXM2-16GB", "7.0", true},
			{"NVIDIA GeForce RTX 2080 Ti", "7.5", true},
			{"NVIDIA GeForce RTX 3070", "8.6", true},
			{"NVIDIA GeForce RTX 4060", "8.9", true},
			{"NVIDIA H100 80GB HBM3", "9.0", true},
			{"NVIDIA GeForce RTX 5060", "12.0", true},
			{"NVIDIA GB10", "12.1", false}, // arm64, no image
		} {
			gpu := chipmatch.ReportedGPU(accelerator.NormalizeGPUName(tc.raw), "nvidia", "", tc.cc)
			if got := chipmatch.Evaluate(gpu, predicate).Matched; got != tc.want {
				t.Errorf("%s on %s: matched = %v, want %v", name, tc.raw, got, tc.want)
			}
		}
	}
}

// With every routed expert on the card the engine stops growing: 52,730 MiB at
// 256K context, measured on a 72 GB card. The claim covers that and leaves the
// rest of a larger card to others.
func TestHy41MayaClaimsWhatTheWholeModelTakes(t *testing.T) {
	const wholeModelMiB = 52730
	_, spec := catalogSpec(t, hy41Model, "maya-xs-nvidia")
	for _, gib := range []float64{71.7, 79.6, 95.6, 139.8} {
		got, err := placement.Resolve(t.Context(), spec.Placement.Resolver,
			placement.GPU{Count: 1, NNodes: 1, Vendor: "nvidia", MinMemoryGiB: gib})
		if err != nil {
			t.Fatal(err)
		}
		if got.GPUMemoryMiBPerDevice < wholeModelMiB || got.GPUMemoryMiBPerDevice > wholeModelMiB+1024 {
			t.Errorf("a %.1f GiB card is claimed for %d MiB, want just over %d", gib, got.GPUMemoryMiBPerDevice, wholeModelMiB)
		}
	}
}
