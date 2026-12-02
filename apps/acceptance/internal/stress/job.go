// Package stress is the acceptance app's job cpu-mem: a short stress-ng
// run that loads every CPU and fills a share of memory with verified
// patterns (--verify), passing only when no stressor failed. The job takes
// no GPU.
package stress

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// Job is the job's name.
const Job = "cpu-mem"

// Parameters.
const (
	paramDuration = "DURATION"
	paramCPU      = "CPU_WORKERS"
	paramVM       = "VM_WORKERS"
	paramMemory   = "MEMORY_PERCENT"
)

var params = []kit.Param{
	{Name: paramDuration, Type: kit.ParamInt, Default: "60", Min: kit.Bound(10), Max: kit.Bound(86400)},
	{Name: paramCPU, Type: kit.ParamInt, Default: "0", Min: kit.Bound(0), Max: kit.Bound(1024)},
	{Name: paramVM, Type: kit.ParamInt, Default: "2", Min: kit.Bound(1), Max: kit.Bound(64)},
	{Name: paramMemory, Type: kit.ParamInt, Default: "25", Min: kit.Bound(1), Max: kit.Bound(80)},
}

// ParamTable is the parameters the job reads.
func ParamTable() []kit.Param { return params }

// Codes.
const (
	codeStressorFailed = "STRESSOR_FAILED"
	codeUntrustworthy  = "METRICS_UNTRUSTWORTHY"
	codeIncomplete     = "STRESS_INCOMPLETE"
	defaultBinary      = "/opt/stress-ng/stress-ng"
)

type env struct {
	DataDir string
	Lookup  func(string) (string, bool)
	Binary  string
	Runner  kit.Runner
	Stdout  io.Writer
	Now     func() time.Time
}

// Run runs the job once.
func Run(ctx context.Context, dataDir string, stdout io.Writer) int {
	return run(ctx, env{DataDir: dataDir, Lookup: os.LookupEnv, Binary: defaultBinary, Runner: kit.DefaultRunner, Stdout: stdout, Now: time.Now})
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
	rec.Backend = "cpu"
	args := []string{
		"--cpu", v.String(paramCPU),
		"--vm", v.String(paramVM), "--vm-bytes", v.String(paramMemory) + "%",
		"--verify", "--timeout", v.String(paramDuration) + "s", "--metrics-brief",
	}
	cmd := kit.Command{Path: e.Binary, Args: args, Env: os.Environ()}
	sess.Logf("exec %s %s", cmd.Path, strings.Join(args, " "))
	p := NewParser()
	out, flush := sess.ToolOutput(p.Line)
	outcome := e.Runner.Run(ctx, cmd, out)
	flush()
	rec.ToolExitCode = outcome.ExitCodePtr()
	if outcome.Cancelled {
		return sess.End(kit.StatusCancelled, kit.ReasonCancelled, "cancelled by SIGTERM; stress-ng was stopped")
	}
	if !outcome.Started {
		return sess.Fail(kit.ReasonToolStart, fmt.Sprintf("start %s: %v", cmd.Path, outcome.Err))
	}
	rep := p.Report()
	rec.Notes = rep.Problems
	res := Judge(rep, outcome.ExitCode)
	return sess.Report(rec, res, fmt.Sprintf("stress-ng exited %d, verdict %s", outcome.ExitCode, res.Verdict))
}

// Judge turns the report into the result: one check of the node per
// stressor (its bogo ops/s as the metric), failed when stress-ng reported
// it failed; untrustworthy metrics warn; a run that exited non-zero or
// ended without its closing line fails as incomplete. The headline is the
// CPU stressor's bogo ops/s.
func Judge(rep Report, exitCode int) runkit.Result {
	names := map[string]bool{}
	for _, m := range rep.Metrics {
		names[m.Stressor] = true
	}
	for n := range rep.Passed {
		names[n] = true
	}
	for n := range rep.Failed {
		names[n] = true
	}
	order := make([]string, 0, len(names))
	for n := range names {
		order = append(order, n)
	}
	sort.Strings(order)
	var checks []runkit.Check
	var headline *runkit.Headline
	for _, n := range order {
		c := runkit.Check{ID: "stress_" + n, Status: runkit.CheckPass, Entity: runkit.Node(),
			Title: &runkit.Text{EN: "stress-ng " + n, ZH: "stress-ng " + n}}
		for _, m := range rep.Metrics {
			if m.Stressor == n {
				c.Metrics = []runkit.Metric{{Name: "bogo_ops_per_s", Value: m.BogoOpsPerS, Unit: "ops/s"}}
				if n == "cpu" {
					headline = &runkit.Headline{Label: runkit.Text{EN: "CPU bogo ops/s", ZH: "CPU bogo ops/s"}, Value: m.BogoOpsPerS, Unit: "ops/s"}
				}
			}
		}
		if failed := rep.Failed[n]; failed > 0 {
			c.Status, c.Code = runkit.CheckFail, codeStressorFailed
			c.Params = map[string]string{"instances": strconv.Itoa(failed)}
			if len(rep.Problems) > 0 {
				c.Params["message"] = kit.Clip(rep.Problems[0])
			}
		}
		checks = append(checks, c)
	}
	if rep.Untrustworthy > 0 {
		checks = append(checks, runkit.Check{ID: "stress_metrics", Status: runkit.CheckWarn, Entity: runkit.Node(), Code: codeUntrustworthy,
			Params: map[string]string{"stressors": strconv.Itoa(rep.Untrustworthy)}, Title: &runkit.Text{EN: "stress-ng metrics", ZH: "stress-ng 指标"}})
	}
	if exitCode != 0 && len(rep.Failed) == 0 || !rep.Completed {
		p := map[string]string{"exit_code": strconv.Itoa(exitCode)}
		if len(rep.Problems) > 0 {
			p["message"] = kit.Clip(rep.Problems[0])
		}
		checks = append(checks, runkit.Check{ID: "stress_run", Status: runkit.CheckFail, Entity: runkit.Node(), Code: codeIncomplete,
			Params: p, Title: &runkit.Text{EN: "stress-ng run", ZH: "stress-ng 运行"}})
	}
	return runkit.Result{Verdict: kit.Verdict(checks), Headline: headline, Checks: checks}
}

// Kind is how the viewer shows the job's records.
func Kind() *kit.Kind {
	return kit.NewCheckedKind(Job, kit.Text{EN: "CPU and memory stress", ZH: "CPU 与内存压力"}, nil)
}
