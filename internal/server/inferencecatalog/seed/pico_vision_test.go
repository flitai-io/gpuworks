package seed

import (
	"slices"
	"strconv"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

func TestPicoVisionOnFourSwitchedSparks(t *testing.T) {
	model, spec := catalogSpec(t, "deepseek-ai/deepseek-v4.1-flash-1017", "fp8-pico-nvidia-gb10-tp4-vision")
	if !slices.Contains(model.InputModalities, "image") ||
		spec.Image != "gpuworks/pico-dgx-ds4:spark-max-c870ce4-vision-r1" ||
		len(spec.Weights.Sources) != 1 || spec.Weights.Sources[0].Subfolder != "rank${GPUWORKS_NODE_RANK}" {
		t.Fatal("expected the image-input profile and per-rank Pico weights")
	}
	for _, tc := range []struct {
		nodes, gpusPerNode int
		wantAccept         bool
	}{
		{1, 1, false},
		{2, 1, false},
		{1, 4, false},
		{4, 2, false},
		{4, 1, true},
	} {
		fit, err := placement.Resolve(t.Context(), spec.Placement.Resolver, placement.GPU{
			Vendor: "nvidia", Count: tc.gpusPerNode, NNodes: tc.nodes, MinMemoryGiB: 120,
		})
		if err != nil {
			t.Fatal(err)
		}
		if (fit.Reason == "") != tc.wantAccept || tc.wantAccept && fit.GPUMemoryMiBPerDevice != 98304 {
			t.Fatalf("placement for %d nodes with %d GPUs each: %+v", tc.nodes, tc.gpusPerNode, fit)
		}
	}
	engine, err := deploy.SelectEngine(spec.Engine)
	if err != nil {
		t.Fatal(err)
	}
	// Empty Custom arguments must enable image input via the *existing* stock
	// --front-bin option. The launcher decides whether this rank runs the front.
	for _, extra := range [][]string{nil, {"--dsfront-option", "hold-s=30"}} {
		for rank := range 4 {
			launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
				Engine: engine, Image: spec.Image, Entrypoint: spec.Entrypoint, TemplateDirs: spec.Dirs,
				ManagedDirGroup: "pico-vision-test",
				Params: deploy.Params{
					TemplateArgs: spec.Args, TemplateEnv: spec.Env, ExtraArgs: extra, ServedName: "pico",
					ModelPath: "/model", Host: "127.0.0.1", APIPort: 30000, MetricsPortSeparate: true,
					NNodes: 4, NodeRank: rank, Headless: rank != 0, AssignedGPUs: 1, TensorParallel: 1,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(launch.Entrypoint, []string{"/opt/pico/picolaunch"}) ||
				launch.Env["PICO_VISION_MODEL_DIR"] != "/model/rank0/vision" || slices.Contains(launch.Argv, "--vision-addr") {
				t.Fatalf("rank %d: entrypoint=%v argv=%v env=%v", rank, launch.Entrypoint, launch.Argv, launch.Env)
			}
			for k, want := range map[string]string{"--rank": strconv.Itoa(rank), "--nnodes": "4", "--front-bin": "/opt/pico/vision-front"} {
				if got, ok := deploy.LaunchFlag(launch.Argv, k); !ok || got != want {
					t.Fatalf("rank %d %s = %q, want %q", rank, k, got, want)
				}
			}
			_, scoped := deploy.LaunchFlag(launch.Argv, "--dsfront-option")
			if scoped != (len(extra) > 0) {
				t.Fatalf("rank %d: unexpected frontend overrides %v", rank, launch.Argv)
			}
		}
	}
}
