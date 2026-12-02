// Package nvbw is the acceptance app's job nvbandwidth: NVIDIA's
// nvbandwidth measures copy-engine memcpy bandwidth host to device, device
// to host and between every pair of GPUs that can reach each other. Each
// GPU gets one check per direction, held to the job's thresholds.
package nvbw

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/nvidia"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// Job is the job's name.
const Job = "nvbandwidth"

// Parameters.
const (
	paramMinH2D  = "MIN_H2D_GBS"
	paramMinD2H  = "MIN_D2H_GBS"
	paramMinD2D  = "MIN_D2D_GBS"
	paramSamples = "SAMPLES"
	paramBuffer  = "BUFFER_MIB"
)

var params = []kit.Param{
	{Name: paramMinH2D, Type: kit.ParamNumber, Default: "0", Min: kit.Bound(0), Max: kit.Bound(10000)},
	{Name: paramMinD2H, Type: kit.ParamNumber, Default: "0", Min: kit.Bound(0), Max: kit.Bound(10000)},
	{Name: paramMinD2D, Type: kit.ParamNumber, Default: "0", Min: kit.Bound(0), Max: kit.Bound(10000)},
	{Name: paramSamples, Type: kit.ParamInt, Default: "3", Min: kit.Bound(1), Max: kit.Bound(100)},
	{Name: paramBuffer, Type: kit.ParamInt, Default: "512", Min: kit.Bound(16), Max: kit.Bound(8192)},
}

// ParamTable is the parameters the job reads.
func ParamTable() []kit.Param { return params }

// The testcases the job runs.
const (
	tcH2D = "host_to_device_memcpy_ce"
	tcD2H = "device_to_host_memcpy_ce"
	tcD2D = "device_to_device_memcpy_read_ce"
)

// Codes of the job's checks.
const (
	codeH2DLow    = "H2D_BANDWIDTH_LOW"
	codeD2HLow    = "D2H_BANDWIDTH_LOW"
	codeD2DLow    = "D2D_BANDWIDTH_LOW"
	codeNoPeers   = "D2D_NO_PEER_ACCESS"
	codeTestError = "NVBANDWIDTH_TEST_ERROR"
	codeNoValue   = "NVBANDWIDTH_NO_VALUE"
	reasonOutput  = "NVBANDWIDTH_OUTPUT_INVALID"
	defaultBinary = "/opt/nvbandwidth/nvbandwidth"
)

type env struct {
	DataDir string
	Lookup  func(string) (string, bool)
	Prober  interface {
		Devices(ctx context.Context, lookup func(string) (string, bool)) ([]kit.Device, error)
	}
	Binary string
	Runner kit.Runner
	Stdout io.Writer
	Now    func() time.Time
}

// Run runs the job once.
func Run(ctx context.Context, dataDir string, stdout io.Writer) int {
	return run(ctx, env{DataDir: dataDir, Lookup: os.LookupEnv, Prober: nvidia.Prober{}, Binary: defaultBinary,
		Runner: kit.DefaultRunner, Stdout: stdout, Now: time.Now})
}

func run(ctx context.Context, e env) int {
	rec := &kit.CheckedRecord{GPUs: []kit.HostDevice{}}
	sess, err := kit.Begin(e.DataDir, kit.AppName, Job, rec, &rec.Header, e.Stdout, e.Now, e.Lookup)
	if err != nil {
		fmt.Fprintf(e.Stdout, "[%s] %s: %v\n", kit.AppName, kit.ReasonRecordFailed, err)
		return kit.ExitError
	}
	sess.Logf("run %s", sess.Run.ID)
	v, err := kit.ReadParams(params, e.Lookup)
	if err != nil {
		return sess.Fail(kit.ReasonParamInvalid, kit.ErrorText(err))
	}
	rec.Params = v
	devices, err := e.Prober.Devices(ctx, e.Lookup)
	if err == nil && len(devices) == 0 {
		err = kit.ErrNoAccelerator
	}
	if err != nil {
		return sess.Fail(kit.ReasonNoAccelerator, err.Error())
	}
	rec.Backend = "nvidia"
	rec.GPUs = kit.HostDevices(e.Lookup, devices)

	args := []string{"-j", "-i", v.String(paramSamples), "-b", v.String(paramBuffer), "-t", tcH2D, tcD2H}
	if len(devices) > 1 {
		args = append(args, tcD2D)
	}
	env := os.Environ()
	if _, ok := kit.LookupEnv(env, "CUDA_DEVICE_ORDER"); !ok {
		env = kit.ToolEnv(env, []string{"CUDA_DEVICE_ORDER=PCI_BUS_ID"})
	}
	cmd := kit.Command{Path: e.Binary, Args: args, Env: env}
	sess.Logf("exec %s %s", cmd.Path, strings.Join(args, " "))
	var lines []string
	out, flush := sess.ToolOutput(func(l string) { lines = append(lines, l) })
	outcome := e.Runner.Run(ctx, cmd, out)
	flush()
	rec.ToolExitCode = outcome.ExitCodePtr()
	if outcome.Cancelled {
		return sess.End(kit.StatusCancelled, kit.ReasonCancelled, "cancelled by SIGTERM; the tool was stopped")
	}
	if !outcome.Started {
		return sess.Fail(kit.ReasonToolStart, fmt.Sprintf("start %s: %v", cmd.Path, outcome.Err))
	}
	rep, err := Parse([]byte(strings.Join(lines, "\n")))
	if err != nil {
		return sess.Fail(reasonOutput, fmt.Sprintf("nvbandwidth exited with %d without its JSON report", outcome.ExitCode))
	}
	th := Thresholds{H2D: number(v, paramMinH2D), D2H: number(v, paramMinD2H), D2D: number(v, paramMinD2D)}
	res := Judge(rep, len(devices), th, func(i int) int { return runkit.HostGPUIndex(e.Lookup, i) })
	if rep.Error != "" {
		rec.Notes = append(rec.Notes, kit.Clip(rep.Error))
	}
	return sess.Report(rec, res, fmt.Sprintf("%d GPUs, verdict %s", len(devices), res.Verdict))
}

func number(v kit.Values, name string) float64 {
	f, _ := strconv.ParseFloat(v.String(name), 64)
	return f
}

// Thresholds are the least bandwidths (GB/s) a GPU must reach; 0 reports
// without a threshold.
type Thresholds struct {
	H2D, D2H, D2D float64
}

// Judge turns the report into the result: per GPU a host-to-device and a
// device-to-host check, and with more than one GPU a device-to-device
// check (the GPU's slowest peer); a test that did not pass is one failed
// check of the node, and device-to-device waived (no pair of GPUs with
// peer access) is not applicable. The headline is the lowest
// host-to-device bandwidth.
func Judge(rep Report, gpus int, th Thresholds, hostIndex func(int) int) runkit.Result {
	var checks []runkit.Check
	lowest, haveLowest := 0.0, false
	host := func(tcName, id, metric, code string, title runkit.Text, min float64) {
		tc, ok := rep.Testcase(tcName)
		if !ok || tc.Status != StatusPassed {
			checks = append(checks, testFailure(tcName, tc, ok, rep.Error))
			return
		}
		for i := 0; i < gpus; i++ {
			c := runkit.Check{ID: id, Entity: runkit.GPU(hostIndex(i)), Title: &title}
			val, ok := tc.Column(i)
			if !ok {
				c.Status, c.Code = runkit.CheckFail, codeNoValue
				checks = append(checks, c)
				continue
			}
			c.Metrics = []runkit.Metric{{Name: metric, Value: val, Unit: "GB/s"}}
			checks = append(checks, kit.Threshold{Min: min}.Judge(c, code))
			if tcName == tcH2D && (!haveLowest || val < lowest) {
				lowest, haveLowest = val, true
			}
		}
	}
	host(tcH2D, "nvbw_h2d", "h2d_bandwidth", codeH2DLow, runkit.Text{EN: "Host to device bandwidth", ZH: "主机到设备带宽"}, th.H2D)
	host(tcD2H, "nvbw_d2h", "d2h_bandwidth", codeD2HLow, runkit.Text{EN: "Device to host bandwidth", ZH: "设备到主机带宽"}, th.D2H)
	if gpus > 1 {
		tc, ok := rep.Testcase(tcD2D)
		title := runkit.Text{EN: "Device to device bandwidth", ZH: "设备间带宽"}
		switch {
		case ok && tc.Status == StatusWaived:
			checks = append(checks, runkit.Check{ID: "nvbw_d2d", Status: runkit.CheckNA, Entity: runkit.Node(), Code: codeNoPeers, Title: &title})
		case !ok || tc.Status != StatusPassed:
			checks = append(checks, testFailure(tcD2D, tc, ok, rep.Error))
		default:
			for i := 0; i < gpus; i++ {
				c := runkit.Check{ID: "nvbw_d2d", Entity: runkit.GPU(hostIndex(i)), Title: &title}
				val, ok := tc.RowMin(i)
				if !ok {
					c.Status, c.Code = runkit.CheckNA, codeNoPeers
					checks = append(checks, c)
					continue
				}
				c.Metrics = []runkit.Metric{{Name: "d2d_min_bandwidth", Value: val, Unit: "GB/s"}}
				checks = append(checks, kit.Threshold{Min: th.D2D}.Judge(c, codeD2DLow))
			}
		}
	}
	res := runkit.Result{Verdict: kit.Verdict(checks), Checks: checks}
	if haveLowest {
		res.Headline = &runkit.Headline{Label: runkit.Text{EN: "Lowest host to device", ZH: "最低主机到设备带宽"}, Value: lowest, Unit: "GB/s"}
	}
	return res
}

func testFailure(name string, tc Testcase, found bool, topError string) runkit.Check {
	msg := tc.Error
	switch {
	case !found && topError != "":
		msg = topError
	case !found:
		msg = "the testcase is missing from the output"
	case msg == "":
		msg = "status " + tc.Status
	}
	return runkit.Check{ID: "nvbw_" + name, Status: runkit.CheckFail, Entity: runkit.Node(), Code: codeTestError,
		Params: map[string]string{"testcase": name, "message": kit.Clip(msg)},
		Title:  &runkit.Text{EN: "nvbandwidth " + name, ZH: "nvbandwidth " + name}}
}

// Kind is how the viewer shows the job's records.
func Kind() *kit.Kind {
	return kit.NewCheckedKind(Job, kit.Text{EN: "GPU memcpy bandwidth", ZH: "GPU 拷贝带宽"}, nil)
}
