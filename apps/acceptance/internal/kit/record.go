// Package kit is what the acceptance app's jobs share: reading a job's
// parameters from the environment, running the wrapped tool with its output
// streamed and SIGTERM handled, writing one run record per run into the
// app's data directory, and the web viewer that lists the records of every
// job under the base path the platform serves it at.
//
// A run record is a directory runs/<job>/<id>/ below the data directory:
// the job (the record's kind) is the directory it sits in. It holds
// output.log (the tool's output, appended while it runs) and result.json
// (written once, atomically, when the run ends), whose "job" field names
// the same kind. The viewer only reads.
package kit

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Names inside the data directory.
const (
	RunsDir    = "runs"
	ResultFile = "result.json"
	LogFile    = "output.log"
)

// Status is how a run ended.
type Status string

// Run statuses. Failed means the tool ran and found a problem (or exited
// non-zero); error means the run could not be carried out (bad parameters,
// no accelerator, the tool would not start).
const (
	StatusPassed    Status = "passed"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
	StatusError     Status = "error"
)

// Exit codes of a job. The platform only reads zero versus non-zero; the
// distinct values help someone reading `docker compose run` output.
const (
	ExitPassed    = 0
	ExitFailed    = 1
	ExitError     = 2
	ExitCancelled = 143 // 128 + SIGTERM, what a shell reports for a terminated job
)

// ExitCode is the job's exit code for a run that ended with s.
func (s Status) ExitCode() int {
	switch s {
	case StatusPassed:
		return ExitPassed
	case StatusFailed:
		return ExitFailed
	case StatusCancelled:
		return ExitCancelled
	default:
		return ExitError
	}
}

// Reason codes in a run record (Header.Reason). The message beside a code is
// an English explanation for the log; the code is what a reader matches on.
const (
	ReasonParamInvalid     = "PARAM_INVALID"
	ReasonNoAccelerator    = "NO_ACCELERATOR"
	ReasonToolStart        = "TOOL_START_FAILED"
	ReasonToolExit         = "TOOL_EXIT_NONZERO"
	ReasonCancelled        = "CANCELLED"
	ReasonOutputIncomplete = "OUTPUT_INCOMPLETE"
	ReasonRecordFailed     = "RECORD_FAILED"
)

// Header is the part of a run record every app shares; an app's record type
// embeds it, so its fields sit at the top level of result.json.
type Header struct {
	ID              string    `json:"id"`
	App             string    `json:"app"`
	Job             string    `json:"job"`
	Status          Status    `json:"status"`
	Reason          string    `json:"reason,omitempty"`
	Message         string    `json:"message,omitempty"`
	StartedAt       time.Time `json:"started_at"`
	EndedAt         time.Time `json:"ended_at"`
	DurationSeconds float64   `json:"duration_seconds"`
	// Backend is the accelerator backend that ran the tool ("nvidia"); empty
	// when the run ended before one was chosen.
	Backend string `json:"backend,omitempty"`
	// ToolExitCode is the wrapped tool's exit code; nil when the tool did not
	// start or was killed by a signal.
	ToolExitCode *int `json:"tool_exit_code"`
}

// RunHeader gives the viewer the shared part of any record that embeds Header.
func (h *Header) RunHeader() *Header { return h }

// Finish sets the end of the run and its outcome.
func (h *Header) Finish(end time.Time, s Status, reason, message string) {
	h.EndedAt = end.UTC()
	h.DurationSeconds = end.Sub(h.StartedAt).Round(time.Millisecond).Seconds()
	h.Status = s
	h.Reason = reason
	h.Message = message
}

var runIDPattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{8}$`)

// platformRunIDPattern is the ID the platform gives a job run
// (GPUWORKS_JOB_RUN_ID), with "-r<rank>" for a rank other than 0 of a run
// over several nodes (RunID).
var (
	platformRunIDPattern     = regexp.MustCompile(`^jobrun-[0-9a-f]{12}(-r[1-9][0-9]{0,3})?$`)
	platformBaseRunIDPattern = regexp.MustCompile(`^jobrun-[0-9a-f]{12}$`)
)

// EnvJobRunID is where the platform tells a job its run's ID; it also names
// the page that shows the run (the job's result_page), so a record kept
// under it is the one the console opens.
const EnvJobRunID = "GPUWORKS_JOB_RUN_ID"

// envNodeRank is this node's rank in a run over several nodes (0-based).
const envNodeRank = "NODE_RANK"

// ValidRunID reports whether id has the shape NewRunID or RunID produces.
// The viewer refuses any other id before it touches the file system.
func ValidRunID(id string) bool {
	return runIDPattern.MatchString(id) || platformRunIDPattern.MatchString(id)
}

// RunID is the ID a run's record is kept under. On the platform it is the
// run's own ID (GPUWORKS_JOB_RUN_ID), so the console's link to the run's
// result page finds the record; a rank other than 0 of a run over several
// nodes, which shares the data directory with rank 0, appends "-r<rank>".
// Off the platform (no GPUWORKS_JOB_RUN_ID, or one of another shape) it is
// NewRunID's.
func RunID(lookup func(string) (string, bool), start time.Time, random io.Reader) (string, error) {
	if id, ok := lookup(EnvJobRunID); ok && platformBaseRunIDPattern.MatchString(id) {
		if rank, ok := lookup(envNodeRank); ok && rank != "" && rank != "0" {
			id += "-r" + rank
		}
		if platformRunIDPattern.MatchString(id) {
			return id, nil
		}
	}
	return NewRunID(start, random)
}

// NewRunID is the start time in UTC and eight random hex digits, so ids
// sort by time and two runs started in the same second (two ranks of one
// multi-node run writing to a shared data directory) do not collide.
func NewRunID(start time.Time, random io.Reader) (string, error) {
	b := make([]byte, 4)
	if _, err := io.ReadFull(random, b); err != nil {
		return "", err
	}
	return start.UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(b), nil
}

// Run is one run record being written.
type Run struct {
	ID  string
	Dir string
	// Log is output.log, open for appending the tool's output.
	Log *os.File
}

var kindPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidKind reports whether job can name a kind of record: the directory
// below runs/ its records sit in, so lower-case words joined by '-'.
func ValidKind(job string) bool { return kindPattern.MatchString(job) }

// CreateRun makes runs/<job>/<id>/ under dataDir, the id being RunID's
// (lookup reads the environment), and opens its output.log. A run whose
// directory exists already (the platform ran the same run's container
// again) is refused rather than written over.
func CreateRun(dataDir, job string, start time.Time, lookup func(string) (string, bool)) (*Run, error) {
	if !ValidKind(job) {
		return nil, fmt.Errorf("job %q cannot name a records directory", job)
	}
	id, err := RunID(lookup, start, rand.Reader)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(dataDir, RunsDir, job, id)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, err
	}
	log, err := os.OpenFile(filepath.Join(dir, LogFile), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return &Run{ID: id, Dir: dir, Log: log}, nil
}

// WriteResult writes result.json atomically and closes the log.
func (r *Run) WriteResult(v any) error {
	err := WriteJSONAtomic(filepath.Join(r.Dir, ResultFile), v)
	if cerr := r.Log.Close(); err == nil {
		err = cerr
	}
	return err
}

// WriteJSONAtomic writes v as indented JSON to path through a temporary file
// in the same directory and a rename, so a reader sees either no file or the
// whole of it, never a half-written one.
func WriteJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("publish %s: %w", filepath.Base(path), err)
	}
	return nil
}
