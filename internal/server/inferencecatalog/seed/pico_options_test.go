package seed

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/deploy"
)

const pico1017Model = "deepseek-ai/deepseek-v4.1-flash-1017"

func TestPicoProfilesForwardDeploymentOptions(t *testing.T) {
	for _, profile := range []string{"fp8-pico-nvidia-gb10-tp4", "fp8-pico-nvidia-gb10-tp4-max-speed", "fp8-pico-nvidia-gb10-tp4-ring"} {
		t.Run(profile, func(t *testing.T) {
			_, spec := catalogSpec(t, pico1017Model, profile)
			engine, err := deploy.SelectEngine(spec.Engine)
			if err != nil {
				t.Fatal(err)
			}
			extra, err := deploy.ParseArgsText("--dsfront-option hold-s=30 --engine-option max-ctx=32768")
			if err != nil {
				t.Fatal(err)
			}
			launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
				Engine: engine, Entrypoint: spec.Entrypoint, Image: spec.Image, TemplateDirs: spec.Dirs,
				ManagedDirGroup: "pico-template-test",
				Params: deploy.Params{TemplateArgs: spec.Args, ExtraArgs: extra, Host: "127.0.0.1",
					APIPort: 30000, MetricsPortSeparate: true, ServedName: "pico", ModelPath: "/model",
					NNodes: 4, TensorParallel: 1, AssignedGPUs: 1},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(launch.Entrypoint, []string{"/opt/pico/picolaunch"}) ||
				spec.Image != "gpuworks/pico-dgx-ds4:spark-max-c870ce4-r2" ||
				len(launch.Argv) < len(extra) || !slices.Equal(launch.Argv[len(launch.Argv)-len(extra):], extra) ||
				slices.Contains(launch.Argv, "--") || slices.Contains(launch.Argv, "--front-bin") {
				t.Fatalf("unexpected text launch: image=%q entrypoint=%q argv=%q", spec.Image, launch.Entrypoint, launch.Argv)
			}
		})
	}
}
