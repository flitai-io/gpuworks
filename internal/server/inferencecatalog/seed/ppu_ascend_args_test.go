package seed

import (
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/deploy"
)

func TestEveryPPUSpecAvoidsAscendArgs(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	judged := 0
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			if spec.GPUs.Vendor != "ppu" {
				continue
			}
			judged++
			checkPPUArgs(t, model.ModelID+"/"+spec.Name, spec.Args)
		}
	}
	if judged == 0 {
		t.Fatal("no PPU specs found in the built-in catalog")
	}
	t.Logf("checked %d PPU specs", judged)
}

func TestQwen3SmallPPUFP8LaunchAvoidsAscendArgs(t *testing.T) {
	_, spec := catalogSpec(t, "qwen/qwen3-0.6b", "fp8-sglang-ppu-e5be0803")
	engine, err := deploy.SelectEngine(spec.Engine)
	if err != nil {
		t.Fatal(err)
	}
	input := builtinLaunchInput(engine, spec.GPUs.Vendor, spec, launchOption{runtimeDriver: "docker"}, 1, 1, nil)
	launch, err := deploy.ResolveLaunch(input)
	if err != nil {
		t.Fatal(err)
	}
	checkPPUArgs(t, spec.Name, slices.Concat(launch.Entrypoint, launch.Argv))
}

func checkPPUArgs(t *testing.T, name string, args []string) {
	t.Helper()
	for i, token := range args {
		flag, value, inline := strings.Cut(token, "=")
		if !inline && i+1 < len(args) {
			value = args[i+1]
		}
		if (flag == "--device" && value == "npu") || (flag == "--attention-backend" && value == "ascend") {
			t.Errorf("%s uses Ascend-only option %s %s on PPU", name, flag, value)
		}
	}
}
