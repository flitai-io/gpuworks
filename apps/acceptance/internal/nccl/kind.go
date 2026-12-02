// Package nccl is the acceptance app's three NCCL jobs, one nccl-tests
// collective each over every GPU visible to the container:
//
//   - nccl-single: on one node, over the fastest path NCCL finds (NVLink,
//     PCIe peer-to-peer, shared memory).
//   - nccl-multi: one rank of a run over several nodes (the platform's rank
//     contract), across the nodes' network.
//   - nccl-nic: on one node with NCCL's peer-to-peer and shared-memory
//     transports disabled, so the GPUs talk through the node's network
//     adapters (NCCL's NET transport): the single-node check of the
//     InfiniBand (or socket) path.
//
// Each run's records are the kind of its job in the app's viewer.
package nccl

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

// Mode is one of the package's jobs.
type Mode struct {
	// Job is its name: subcommand, compose service and kind of records.
	Job   string
	Title kit.Text
	// MultiNode reads the platform's rank contract.
	MultiNode bool
	// ForceNet disables NCCL's peer-to-peer and shared-memory transports.
	ForceNet bool
}

// The jobs.
var (
	Single = Mode{Job: "nccl-single", Title: kit.Text{EN: "NCCL (one node)", ZH: "NCCL（单节点）"}}
	Multi  = Mode{Job: "nccl-multi", Title: kit.Text{EN: "NCCL (several nodes)", ZH: "NCCL（多节点）"}, MultiNode: true}
	NIC    = Mode{Job: "nccl-nic", Title: kit.Text{EN: "NCCL through the NICs", ZH: "NCCL（经网卡）"}, ForceNet: true}
)

// ParamTable is the parameters the job reads, which its compose service
// declares. The rank variables are not among them: the platform sets them.
func (m Mode) ParamTable() []kit.Param {
	if m.ForceNet {
		return append(append([]kit.Param{}, testParams...), transportParam)
	}
	return testParams
}

// Run runs the job once with the image's nccl-tests and returns its exit
// code.
func (m Mode) Run(ctx context.Context, dataDir string, stdout io.Writer) int {
	return runTest(ctx, jobEnv{
		Mode:    m,
		DataDir: dataDir,
		Lookup:  os.LookupEnv,
		Testers: []Tester{&ncclTester{Dir: defaultNCCLTests, Prober: nvidia.Prober{}}},
		Runner:  kit.DefaultRunner,
		Stdout:  stdout,
		Now:     time.Now,
		SysRoot: "/sys",
	})
}

//go:embed detail.html
var detailFS embed.FS

// Kind is how the viewer shows the job's records.
func (m Mode) Kind() *kit.Kind {
	return kit.NewKind(kit.Kind{
		Job:        m.Job,
		Title:      m.Title,
		Detail:     detailFS,
		DetailFile: "detail.html",
		Messages:   viewerMessages,
	}, summarize)
}

func summarize(r *Result) kit.Summary {
	s := kit.Summary{GPUs: len(r.GPUs)}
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
		if r.Transport != "" {
			s.Headline += " · " + r.Transport
		}
	}
	return s
}

var viewerMessages = map[string]kit.Text{
	"test":         {EN: "Collective", ZH: "集合通信"},
	"min_bytes":    {EN: "Min size", ZH: "最小消息"},
	"max_bytes":    {EN: "Max size", ZH: "最大消息"},
	"iters":        {EN: "Iterations", ZH: "迭代次数"},
	"check":        {EN: "Data check", ZH: "数据校验"},
	"min_busbw":    {EN: "Least bus bandwidth (GB/s)", ZH: "最低总线带宽（GB/s）"},
	"transport":    {EN: "Transport", ZH: "传输方式"},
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
