// Package burn is the acceptance app's job burn: it loads every GPU visible
// to the container with gpu-burn for DURATION seconds and passes only if
// every one of them came through without a fault. Its records are the kind
// "burn" of the app's viewer.
package burn

import (
	"context"
	"embed"
	"fmt"
	"io"
	"os"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/nvidia"
)

// Job is the job's name: its subcommand, its compose service and the kind
// of its records.
const Job = jobName

// ParamTable is the parameters the job reads, which its compose service
// declares.
func ParamTable() []kit.Param { return burnParams }

// Run runs the job once with the image's gpu-burn and returns its exit code.
func Run(ctx context.Context, dataDir string, stdout io.Writer) int {
	return runBurn(ctx, jobEnv{
		DataDir: dataDir,
		Lookup:  os.LookupEnv,
		Burners: []Burner{&nvidiaBurner{Tool: defaultGPUBurn, Prober: nvidia.Prober{}}},
		Runner:  kit.DefaultRunner,
		Stdout:  stdout,
		Now:     time.Now,
	})
}

//go:embed detail.html
var detailFS embed.FS

// Kind is how the viewer shows the job's records.
func Kind() *kit.Kind {
	return kit.NewKind(kit.Kind{
		Job:        jobName,
		Title:      kit.Text{EN: "GPU burn-in", ZH: "GPU 烤机"},
		Detail:     detailFS,
		DetailFile: "detail.html",
		Messages:   viewerMessages,
	}, summarize)
}

func summarize(r *Result) kit.Summary {
	s := kit.Summary{GPUs: len(r.GPUs), Failures: failedCount(r.GPUs)}
	if r.Params != nil {
		s.Headline = fmt.Sprintf("%s · %s", r.Params.Precision, kit.FormatSeconds(float64(r.Params.DurationSeconds)))
	}
	return s
}

var viewerMessages = map[string]kit.Text{
	"gpu":          {EN: "GPU", ZH: "GPU"},
	"model":        {EN: "Model", ZH: "型号"},
	"uuid":         {EN: "UUID", ZH: "UUID"},
	"passed":       {EN: "Passed", ZH: "通过"},
	"tool_verdict": {EN: "gpu-burn verdict", ZH: "gpu-burn 判定"},
	"errors":       {EN: "Faulty results", ZH: "错误结果数"},
	"iterations":   {EN: "Iterations", ZH: "迭代数"},
	"peak_temp":    {EN: "Peak temp (°C)", ZH: "最高温度（°C）"},
	"gflops_peak":  {EN: "Peak Gflop/s", ZH: "峰值 Gflop/s"},
	"gflops_mean":  {EN: "Mean Gflop/s", ZH: "平均 Gflop/s"},
	"problem":      {EN: "Problem", ZH: "问题"},
	"duration_s":   {EN: "Duration (s)", ZH: "时长（秒）"},
	"memory_pct":   {EN: "Memory (%)", ZH: "显存（%）"},
	"precision":    {EN: "Precision", ZH: "精度"},
	"max_temp":     {EN: "Temperature limit (°C)", ZH: "温度上限（°C）"},
	"notes":        {EN: "Tool errors", ZH: "工具报错"},
}
