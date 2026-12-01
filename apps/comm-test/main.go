// Command comm-test-app is the collective communication test app: `serve`
// is its resident web service listing past runs, `all-reduce` its job,
// which runs one nccl-tests collective over every GPU visible to the
// container, alone or as one rank of a run over several nodes. See
// README.md.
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

// app is the binary. The web port default is compose's
// ${GPUWORKS_WEB_PORT:-8081}: not 8080, so the app can run beside the
// burn-in app without the platform.
var app = runkit.App{
	Binary:         "comm-test-app",
	Job:            jobName,
	DefaultWebPort: 8081,
	RunJob: func(ctx context.Context, dataDir string, stdout io.Writer) int {
		return runTest(ctx, jobEnv{
			DataDir: dataDir,
			Lookup:  os.LookupEnv,
			Testers: []Tester{&ncclTester{Dir: defaultNCCLTests, Prober: nvidia.Prober{}}},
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
		Title:      runkit.Text{EN: "Communication test", ZH: "通信测试"},
		Summarize:  summarize,
		Detail:     detailFS,
		DetailFile: "web/detail.html",
		Messages:   viewerMessages,
	}
}

func summarize(r *Result) runkit.Summary {
	s := runkit.Summary{GPUs: len(r.GPUs)}
	for _, row := range r.Rows {
		if row.wrongTotal() > 0 {
			s.Failures++
		}
	}
	if r.World.MultiNode() {
		s.Label = fmt.Sprintf("rank %d / %d", r.World.Rank, r.World.Size)
	}
	if r.Params != nil {
		s.Headline = r.Params.Test
		if r.AvgBusBandwidthGBs != nil {
			s.Headline += fmt.Sprintf(" · %.2f GB/s", *r.AvgBusBandwidthGBs)
		}
	}
	return s
}

var viewerMessages = map[string]runkit.Text{
	"test":         {EN: "Collective", ZH: "集合通信"},
	"min_bytes":    {EN: "Min size", ZH: "最小消息"},
	"max_bytes":    {EN: "Max size", ZH: "最大消息"},
	"iters":        {EN: "Iterations", ZH: "迭代次数"},
	"check":        {EN: "Data check", ZH: "数据校验"},
	"world":        {EN: "Nodes", ZH: "节点数"},
	"rank_of":      {EN: "Rank", ZH: "序号"},
	"master":       {EN: "Rendezvous", ZH: "汇合地址"},
	"devices":      {EN: "Devices", ZH: "设备"},
	"host":         {EN: "Host", ZH: "主机"},
	"device":       {EN: "Device", ZH: "设备号"},
	"model":        {EN: "Model", ZH: "型号"},
	"bandwidth":    {EN: "Bandwidth", ZH: "带宽"},
	"size":         {EN: "Size", ZH: "消息大小"},
	"count":        {EN: "Count", ZH: "元素数"},
	"type":         {EN: "Type", ZH: "类型"},
	"redop":        {EN: "Op", ZH: "归约"},
	"oop":          {EN: "Out of place", ZH: "非原地"},
	"inp":          {EN: "In place", ZH: "原地"},
	"time_us":      {EN: "Time (µs)", ZH: "时间（µs）"},
	"algbw":        {EN: "algbw (GB/s)", ZH: "algbw（GB/s）"},
	"busbw":        {EN: "busbw (GB/s)", ZH: "busbw（GB/s）"},
	"wrong":        {EN: "#wrong", ZH: "错误数"},
	"avg_busbw":    {EN: "Average bus bandwidth", ZH: "平均总线带宽"},
	"oob":          {EN: "Sizes with wrong values", ZH: "出错的消息大小数"},
	"tool_version": {EN: "nccl-tests version", ZH: "nccl-tests 版本"},
	"rank0_table":  {EN: "Only rank 0 prints the results table; see rank 0's record of this run.", ZH: "只有 0 号节点输出结果表；请看本次运行 0 号节点的记录。"},
	"notes":        {EN: "Tool errors", ZH: "工具报错"},
}
