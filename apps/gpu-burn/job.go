package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

const (
	appName = "gpu-burn"
	jobName = "burn"
)

// Result is a burn run's record, result.json.
type Result struct {
	runkit.Header
	// Params is nil when the parameters were refused.
	Params *Params     `json:"params"`
	GPUs   []GPUResult `json:"gpus"`
	Notes  []string    `json:"notes,omitempty"`
}

// jobEnv is what the burn job runs with; tests replace every part.
type jobEnv struct {
	DataDir string
	Lookup  func(string) (string, bool)
	Burners []Burner
	Runner  runkit.Runner
	Stdout  io.Writer
	Now     func() time.Time
}

// runBurn is the burn job: read the parameters, find the GPUs, run the
// tool for DURATION seconds and write the run record. It returns the job's
// exit code: 0 only when every visible GPU passed.
func runBurn(ctx context.Context, env jobEnv) int {
	rec := &Result{GPUs: []GPUResult{}}
	sess, err := runkit.Begin(env.DataDir, appName, jobName, rec, &rec.Header, env.Stdout, env.Now)
	if err != nil {
		fmt.Fprintf(env.Stdout, "[%s] %s: %v\n", appName, runkit.ReasonRecordFailed, err)
		return runkit.ExitError
	}
	sess.Logf("run %s", sess.Run.ID)

	values, err := runkit.ReadParams(burnParams, env.Lookup)
	if err != nil {
		return sess.End(runkit.StatusError, runkit.ReasonParamInvalid, runkit.ErrorText(err))
	}
	p := paramsFrom(values)
	rec.Params = &p
	sess.Logf("parameters: duration %ds, memory %d%%, precision %s", p.DurationSeconds, p.MemoryPercent, p.Precision)

	burner, devices, err := runkit.SelectBackend(ctx, env.Burners)
	if err != nil {
		return sess.End(runkit.StatusError, runkit.ReasonNoAccelerator, err.Error())
	}
	rec.Backend = burner.Name()
	for _, d := range devices {
		sess.Logf("GPU %d: %s %s", d.Index, d.Name, d.UUID)
	}
	if ctx.Err() != nil {
		return sess.End(runkit.StatusCancelled, runkit.ReasonCancelled, "cancelled before the tool started")
	}

	cmd := burner.Command(p, devices)
	sess.Logf("exec %s %s", cmd.Path, strings.Join(cmd.Args, " "))
	parser := burner.NewParser()
	out, flush := sess.ToolOutput(parser.Line)
	outcome := env.Runner.Run(ctx, cmd, out)
	flush()
	rec.ToolExitCode = outcome.ExitCodePtr()

	if !outcome.Started {
		return sess.End(runkit.StatusError, runkit.ReasonToolStart, fmt.Sprintf("start %s: %v", cmd.Path, outcome.Err))
	}
	report := parser.Report()
	gpus, status, reason, message := judge(devices, report, outcome.ExitCode)
	rec.GPUs = gpus
	rec.Notes = report.Problems
	if outcome.Cancelled {
		return sess.End(runkit.StatusCancelled, runkit.ReasonCancelled, "cancelled by SIGTERM; the tool was stopped")
	}
	if outcome.Err != nil {
		return sess.End(runkit.StatusError, runkit.ReasonToolExit, outcome.Err.Error())
	}
	return sess.End(status, reason, message)
}
