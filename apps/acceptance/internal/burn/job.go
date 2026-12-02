package burn

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

const (
	appName = kit.AppName
	jobName = "burn"
)

// Result is a burn run's record, result.json.
type Result struct {
	kit.Header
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
	Runner  kit.Runner
	Stdout  io.Writer
	Now     func() time.Time
}

// runBurn is the burn job: read the parameters, find the GPUs, run the
// tool for DURATION seconds and write the run record. It returns the job's
// exit code: 0 only when every visible GPU passed.
func runBurn(ctx context.Context, env jobEnv) int {
	rec := &Result{GPUs: []GPUResult{}}
	sess, err := kit.Begin(env.DataDir, appName, jobName, rec, &rec.Header, env.Stdout, env.Now, env.Lookup)
	if err != nil {
		fmt.Fprintf(env.Stdout, "[%s] %s: %v\n", appName, kit.ReasonRecordFailed, err)
		return kit.ExitError
	}
	sess.Logf("run %s", sess.Run.ID)

	values, err := kit.ReadParams(burnParams, env.Lookup)
	if err != nil {
		return sess.End(kit.StatusError, kit.ReasonParamInvalid, kit.ErrorText(err))
	}
	p := paramsFrom(values)
	rec.Params = &p
	sess.Logf("parameters: duration %ds, memory %d%%, precision %s", p.DurationSeconds, p.MemoryPercent, p.Precision)

	burner, devices, err := kit.SelectBackend(ctx, env.Burners)
	if err != nil {
		return sess.End(kit.StatusError, kit.ReasonNoAccelerator, err.Error())
	}
	rec.Backend = burner.Name()
	for _, d := range devices {
		sess.Logf("GPU %d: %s %s", d.Index, d.Name, d.UUID)
	}
	if ctx.Err() != nil {
		return sess.End(kit.StatusCancelled, kit.ReasonCancelled, "cancelled before the tool started")
	}

	cmd := burner.Command(p, devices)
	sess.Logf("exec %s %s", cmd.Path, strings.Join(cmd.Args, " "))
	parser := burner.NewParser()
	out, flush := sess.ToolOutput(parser.Line)
	outcome := env.Runner.Run(ctx, cmd, out)
	flush()
	rec.ToolExitCode = outcome.ExitCodePtr()

	if !outcome.Started {
		return sess.End(kit.StatusError, kit.ReasonToolStart, fmt.Sprintf("start %s: %v", cmd.Path, outcome.Err))
	}
	report := parser.Report()
	gpus, status, reason, message := judge(devices, report, outcome.ExitCode)
	rec.GPUs = gpus
	rec.Notes = report.Problems
	if outcome.Cancelled {
		return sess.End(kit.StatusCancelled, kit.ReasonCancelled, "cancelled by SIGTERM; the tool was stopped")
	}
	if outcome.Err != nil {
		return sess.End(kit.StatusError, kit.ReasonToolExit, outcome.Err.Error())
	}
	if err := runkit.WriteResult(env.Lookup, resultFile(env.Lookup, gpus, status)); err != nil {
		sess.Logf("write the platform result file: %v", err)
	}
	return sess.End(status, reason, message)
}
