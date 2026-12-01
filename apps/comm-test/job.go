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
	appName = "comm-test"
	jobName = "all-reduce"
)

// Reason codes of a communication run besides the shared ones.
const (
	reasonWrongValues  = "WRONG_VALUES"
	reasonWorldInvalid = "WORLD_INVALID"
)

// Result is a run's record, result.json. In a multi-node run every process
// writes its own; World tells them apart and only rank 0's has the table.
type Result struct {
	runkit.Header
	// Params is nil when the parameters were refused.
	Params *Params `json:"params"`
	World  World   `json:"world"`
	// GPUs are the devices visible to this process.
	GPUs []runkit.Device `json:"gpus"`
	// Ranks are the devices nccl-tests reported using.
	Ranks              []RankDevice `json:"ranks"`
	Rows               []Row        `json:"rows"`
	OutOfBounds        *int64       `json:"out_of_bounds"`
	AvgBusBandwidthGBs *float64     `json:"avg_bus_bandwidth_gbs"`
	ToolVersion        string       `json:"tool_version,omitempty"`
	Notes              []string     `json:"notes,omitempty"`
}

// jobEnv is what the job runs with; tests replace every part.
type jobEnv struct {
	DataDir string
	Lookup  func(string) (string, bool)
	Testers []Tester
	Runner  runkit.Runner
	Stdout  io.Writer
	Now     func() time.Time
}

// runTest is the job: read the parameters and the rank contract, find the
// GPUs, run the collective benchmark once and write the run record. It
// returns the job's exit code.
func runTest(ctx context.Context, env jobEnv) int {
	rec := &Result{World: World{Size: 1}, GPUs: []runkit.Device{}, Ranks: []RankDevice{}, Rows: []Row{}}
	sess, err := runkit.Begin(env.DataDir, appName, jobName, rec, &rec.Header, env.Stdout, env.Now)
	if err != nil {
		fmt.Fprintf(env.Stdout, "[%s] %s: %v\n", appName, runkit.ReasonRecordFailed, err)
		return runkit.ExitError
	}
	sess.Logf("run %s", sess.Run.ID)

	p, err := readParams(env.Lookup)
	if err != nil {
		return sess.End(runkit.StatusError, runkit.ReasonParamInvalid, runkit.ErrorText(err))
	}
	rec.Params = &p
	w, err := readWorld(env.Lookup)
	if err != nil {
		return sess.End(runkit.StatusError, reasonWorldInvalid, err.Error())
	}
	rec.World = w
	sess.Logf("parameters: %s, %s to %s bytes, %d iterations, data check %v; rank %d of %d",
		p.Test, p.MinBytes, p.MaxBytes, p.Iters, p.Check, w.Rank, w.Size)

	tester, devices, err := runkit.SelectBackend(ctx, env.Testers)
	if err != nil {
		return sess.End(runkit.StatusError, runkit.ReasonNoAccelerator, err.Error())
	}
	rec.Backend = tester.Name()
	rec.GPUs = devices
	for _, d := range devices {
		sess.Logf("GPU %d: %s %s", d.Index, d.Name, d.UUID)
	}
	if ctx.Err() != nil {
		return sess.End(runkit.StatusCancelled, runkit.ReasonCancelled, "cancelled before the tool started")
	}

	cmd := tester.Command(p, w, devices)
	sess.Logf("exec %s %s", cmd.Path, strings.Join(cmd.Args, " "))
	parser := tester.NewParser()
	out, flush := sess.ToolOutput(parser.Line)
	outcome := env.Runner.Run(ctx, cmd, out)
	flush()
	rec.ToolExitCode = outcome.ExitCodePtr()
	if !outcome.Started {
		return sess.End(runkit.StatusError, runkit.ReasonToolStart, fmt.Sprintf("start %s: %v", cmd.Path, outcome.Err))
	}

	rep := parser.Report()
	rec.Ranks, rec.Rows = rep.Ranks, rep.Rows
	rec.OutOfBounds, rec.AvgBusBandwidthGBs = rep.OutOfBounds, rep.AvgBusBandwidthGBs
	rec.ToolVersion, rec.Notes = rep.Version, rep.Problems
	if outcome.Cancelled {
		return sess.End(runkit.StatusCancelled, runkit.ReasonCancelled, "cancelled by SIGTERM; the tool was stopped")
	}
	if outcome.Err != nil {
		return sess.End(runkit.StatusError, runkit.ReasonToolExit, outcome.Err.Error())
	}
	status, reason, message := judge(p, w, rep, outcome.ExitCode)
	return sess.End(status, reason, message)
}

// judge decides the run from the exit code and the output.
func judge(p Params, w World, rep TestReport, exitCode int) (runkit.Status, string, string) {
	wrongRows := 0
	for _, r := range rep.Rows {
		if r.wrongTotal() > 0 {
			wrongRows++
		}
	}
	oob := int64(0)
	if rep.OutOfBounds != nil {
		oob = *rep.OutOfBounds
	}
	switch {
	case exitCode != 0:
		msg := fmt.Sprintf("nccl-tests exited with %d", exitCode)
		if p.Check && (wrongRows > 0 || oob > 0) {
			msg += fmt.Sprintf(" with wrong values in %d sizes", max(int64(wrongRows), oob))
		} else if len(rep.Problems) > 0 {
			msg += ": " + rep.Problems[0]
		}
		return runkit.StatusFailed, runkit.ReasonToolExit, msg
	case p.Check && (wrongRows > 0 || oob > 0):
		return runkit.StatusFailed, reasonWrongValues, fmt.Sprintf("wrong values in %d sizes", max(int64(wrongRows), oob))
	case w.Rank != 0:
		// Without MPI only rank 0 prints the table; the others' exit code
		// already carries the agreed result (errors are reduced over ranks).
		return runkit.StatusPassed, "", fmt.Sprintf("rank %d of %d completed; the results table is in rank 0's record", w.Rank, w.Size)
	case len(rep.Rows) == 0 || (!rep.Concluded && rep.AvgBusBandwidthGBs == nil):
		// The closing line is new in nccl-tests 2.x; the footer's average
		// is printed by every version.
		return runkit.StatusFailed, runkit.ReasonOutputIncomplete, "nccl-tests ended without its results table"
	}
	msg := fmt.Sprintf("%s over %d GPUs", p.Test, len(rep.Ranks))
	if w.MultiNode() {
		msg += fmt.Sprintf(" on %d nodes", w.Size)
	}
	if rep.AvgBusBandwidthGBs != nil {
		msg += fmt.Sprintf(", average bus bandwidth %.2f GB/s", *rep.AvgBusBandwidthGBs)
	}
	return runkit.StatusPassed, "", msg
}
