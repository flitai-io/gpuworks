// Command gpu-burn-app is the GPU burn-in app: `serve` is its resident web
// service listing past runs, `burn` its job, which loads every GPU visible
// to the container for DURATION seconds and passes only if every one of
// them came through without a fault. See README.md.
package main

import (
	"context"
	"embed"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"gpuworks.ai/gpuworks/apps/internal/nvidia"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// app is the binary; its web port default is compose's
// ${GPUWORKS_WEB_PORT:-8080}.
var app = runkit.App{
	Binary:         "gpu-burn-app",
	Job:            jobName,
	DefaultWebPort: 8080,
	RunJob: func(ctx context.Context, dataDir string, stdout io.Writer) int {
		return runBurn(ctx, jobEnv{
			DataDir: dataDir,
			Lookup:  os.LookupEnv,
			Burners: []Burner{&nvidiaBurner{Tool: defaultGPUBurn, Prober: nvidia.Prober{}}},
			Runner:  runkit.DefaultRunner,
			Stdout:  stdout,
			Now:     time.Now,
		})
	},
	Viewer: func(dataDir, basePath string, logf func(string, ...any)) (http.Handler, error) {
		return newViewer(dataDir, basePath, logf).Handler()
	},
}

func main() {
	os.Exit(app.Main(os.Args[1:], os.Stdout, os.Stderr))
}

//go:embed web/detail.html
var detailFS embed.FS

func newViewer(dataDir, basePath string, logf func(string, ...any)) *runkit.Viewer[Result] {
	return &runkit.Viewer[Result]{
		Store:      runkit.Store[Result]{DataDir: dataDir, App: appName, Logf: logf},
		BasePath:   basePath,
		Title:      runkit.Text{EN: "GPU burn-in", ZH: "GPU 烤机"},
		Summarize:  summarize,
		Detail:     detailFS,
		DetailFile: "web/detail.html",
		Messages:   viewerMessages,
	}
}

func summarize(r *Result) runkit.Summary {
	s := runkit.Summary{GPUs: len(r.GPUs), Failures: failedCount(r.GPUs)}
	if r.Params != nil {
		s.Headline = fmt.Sprintf("%s · %s", r.Params.Precision, runkit.FormatSeconds(float64(r.Params.DurationSeconds)))
	}
	return s
}

var viewerMessages = map[string]runkit.Text{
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
	"notes":        {EN: "Tool errors", ZH: "工具报错"},
}
