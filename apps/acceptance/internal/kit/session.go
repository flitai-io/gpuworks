package kit

import (
	"fmt"
	"io"
	"time"

	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// Session is one run of a job from its record's point of view: it owns the
// run directory, tees what it reports into the run's log, and writes the
// record once at the end.
type Session struct {
	Run    *Run
	header *Header
	record any
	stdout io.Writer
	now    func() time.Time
	lookup func(string) (string, bool)
}

// Begin creates the run directory under dataDir (its id from lookup, the
// environment: RunID) and fills h (the Header
// embedded in record) with the run's identity and start time.
func Begin(dataDir, app, job string, record any, h *Header, stdout io.Writer, now func() time.Time, lookup func(string) (string, bool)) (*Session, error) {
	start := now().UTC()
	run, err := CreateRun(dataDir, job, start, lookup)
	if err != nil {
		return nil, fmt.Errorf("create the run record under %s: %w", dataDir, err)
	}
	h.ID = run.ID
	h.App = app
	h.Job = job
	h.StartedAt = start
	return &Session{Run: run, header: h, record: record, stdout: stdout, now: now, lookup: lookup}, nil
}

// Logf writes one line of the wrapper's own to stdout and the run's log,
// marked so it is not mistaken for the tool's output.
func (s *Session) Logf(format string, args ...any) {
	line := fmt.Sprintf("[%s] %s\n", s.header.App, fmt.Sprintf(format, args...))
	_, _ = io.WriteString(s.stdout, line)
	_, _ = io.WriteString(s.Run.Log, line)
}

// ToolOutput is the writer to give Runner.Run: it streams to stdout (the
// platform's log of the job), appends to output.log and feeds lines to fn.
// The returned func flushes a last unterminated line.
func (s *Session) ToolOutput(fn LineFunc) (io.Writer, func()) {
	lw := NewLineWriter(fn)
	return io.MultiWriter(s.stdout, s.Run.Log, lw), func() { _ = lw.Close() }
}

// End records the outcome, writes result.json atomically and returns the
// job's exit code. When the record cannot be written the run is an error
// whatever the tool did: the platform must not count a run nobody can see.
func (s *Session) End(status Status, reason, message string) int {
	s.header.Finish(s.now(), status, reason, message)
	if message != "" {
		s.Logf("%s: %s", status, message)
	} else {
		s.Logf("%s", status)
	}
	if err := s.Run.WriteResult(s.record); err != nil {
		_, _ = fmt.Fprintf(s.stdout, "[%s] %s: write %s: %v\n", s.header.App, ReasonRecordFailed, ResultFile, err)
		return ExitError
	}
	return status.ExitCode()
}

// Fail ends a run that stopped before it had anything to report about the
// GPUs (bad parameters, no accelerator, a tool that would not start or
// failed to run): the platform's result file says so in one check about
// the node, coded by reason, and the run ends as an error.
func (s *Session) Fail(reason, message string) int {
	res := runkit.Result{Verdict: runkit.VerdictFail, Checks: []runkit.Check{{
		ID: s.header.Job, Status: runkit.CheckFail, Entity: runkit.Node(), Code: reason,
		Params: map[string]string{"message": truncate(message, 200)},
	}}}
	if err := runkit.WriteResult(s.lookup, res); err != nil {
		s.Logf("write the platform result file: %v", err)
	}
	return s.End(StatusError, reason, message)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
