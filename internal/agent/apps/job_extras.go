package apps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// What a job run gets beside its container (ADR 0149): its node-local
// endpoint (the gateway, calls and the platform API, carried on gateway
// streams named by the run's ID), the models its parameters name (bound
// read-only), a progress file the agent reads while it runs, and, once it
// exited, its log captured into the state directory before the container
// is removed (an exited container would pin its image), with its final
// status recorded so a restarted agent reports the end instead of a lost
// container. The files are the run's (<state>/apps/jobs/<id>.*) and go
// with it.

// EnvProgressFile is the environment variable naming the file a job may
// write its progress to.
const EnvProgressFile = "GPUWORKS_PROGRESS_FILE"

// jobFile is one of run id's files in the state directory ("" without one).
func (m *Manager) jobFile(id, suffix string) string {
	if m.cfg.StateDir == "" {
		return ""
	}
	return filepath.Join(m.cfg.StateDir, "apps", "jobs", id+suffix)
}

// Suffixes of a run's files beside its created marker and result directory.
const (
	jobLogSuffix   = ".log"
	jobFinalSuffix = ".final"
)

// openJobEndpoint opens the run's endpoint on its port while it has not
// ended; a port another process holds fails the run.
func (w *jobWorker) openJobEndpoint(spec proto.AppJobRun) error {
	if spec.EndpointPort <= 0 || (w.ep != nil && w.ep.port == spec.EndpointPort) {
		return nil
	}
	w.closeJobEndpoint()
	ep, err := w.m.listenGateway(w.id, spec.EndpointPort)
	if err != nil {
		return &jobFailure{proto.ErrorAppJobEndpoint, fmt.Sprintf("the run's endpoint port %d: %v", spec.EndpointPort, err)}
	}
	w.ep = ep
	return nil
}

func (w *jobWorker) closeJobEndpoint() {
	if w.ep != nil {
		w.ep.close()
		w.ep = nil
	}
}

// modelMounts are the run's models as read-only binds, each a directory
// that exists on this node.
func modelMounts(spec proto.AppJobRun) ([]runtime.Mount, error) {
	var out []runtime.Mount
	for _, m := range spec.ModelMounts {
		if !filepath.IsAbs(m.HostPath) || !filepath.IsAbs(m.Target) {
			return nil, &jobFailure{proto.ErrorAppJobModelMount, "model " + m.Param + ": not an absolute path"}
		}
		info, err := os.Stat(m.HostPath)
		if err != nil || !info.IsDir() {
			return nil, &jobFailure{proto.ErrorAppJobModelMount, fmt.Sprintf("model %s: %s is not a directory on this node", m.Param, m.HostPath)}
		}
		out = append(out, runtime.Mount{Source: m.HostPath, Target: m.Target, ReadOnly: true})
	}
	return out, nil
}

// progressEvery is how often a running job's progress file is read at most.
var progressEvery = proto.AppJobProgressEvery * time.Second

// progress is what a worker knows of its job's progress file.
type progress struct {
	checked time.Time
	modTime time.Time
	sent    []byte
}

// pollProgress reads the run's progress file while the run runs, no more
// often than progressEvery (readProgress).
func (w *jobWorker) pollProgress(now time.Time) []byte {
	if now.Sub(w.prog.checked) < progressEvery {
		return nil
	}
	w.prog.checked = now
	return w.readProgress()
}

// lastProgress reads the run's progress file once more after its container
// exited, whatever the rate: what a job writes in its last seconds goes
// with its final status instead of being lost (readProgress).
func (w *jobWorker) lastProgress() []byte {
	return w.readProgress()
}

// readProgress reads the run's progress file when its modification time
// moved and returns its content when it differs from what was sent (nil
// otherwise). Like the result file it must be a regular file of the run's
// own directory, read without following a link.
func (w *jobWorker) readProgress() []byte {
	dir := w.m.jobResultDir(w.id)
	if dir == "" {
		return nil
	}
	path := filepath.Join(dir, proto.AppJobProgressName)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.ModTime().Equal(w.prog.modTime) || info.Size() > proto.AppJobProgressMax {
		return nil
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, proto.AppJobProgressMax+1))
	if err != nil || len(data) > proto.AppJobProgressMax {
		return nil
	}
	w.prog.modTime = info.ModTime()
	if bytes.Equal(data, w.prog.sent) {
		return nil
	}
	w.prog.sent = data
	return data
}

// captureLog keeps the last proto.AppJobLogMax bytes of the container's log
// in the run's log file, written whole before it replaces an earlier one.
func (m *Manager) captureLog(ctx context.Context, driver runtime.Driver, id, name string) error {
	path := m.jobFile(id, jobLogSuffix)
	if path == "" {
		return nil
	}
	rc, err := driver.Logs(ctx, name, false, 0)
	if err != nil {
		return err
	}
	defer rc.Close()
	tail := &tailBuffer{max: proto.AppJobLogMax}
	if _, err := io.Copy(tail, rc); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, tail.bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	max int
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) bytes() []byte { return t.buf }

// writeFinal records run id's final status: a restarted agent that finds
// the container gone reports it again rather than a lost container.
func (m *Manager) writeFinal(id string, st proto.AppJobRunStatus) error {
	path := m.jobFile(id, jobFinalSuffix)
	if path == "" {
		return errors.New("no state directory")
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

// readFinal is run id's recorded final status, if there is one.
func (m *Manager) readFinal(id string) (proto.AppJobRunStatus, bool) {
	path := m.jobFile(id, jobFinalSuffix)
	if path == "" {
		return proto.AppJobRunStatus{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return proto.AppJobRunStatus{}, false
	}
	var st proto.AppJobRunStatus
	if json.Unmarshal(raw, &st) != nil || st.ID != id || !proto.AppJobRunFinal(st.State) {
		return proto.AppJobRunStatus{}, false
	}
	return st, true
}

// retireContainer captures an exited container's log, records the run's
// final status and removes the container. A capture or record that fails
// keeps the container (its log stays readable there); it is removed with
// the run.
func (w *jobWorker) retireContainer(ctx context.Context, driver runtime.Driver, name string, final *proto.AppJobRunStatus) {
	if err := w.m.captureLog(ctx, driver, w.id, name); err != nil {
		w.m.log.Warn("job run log capture failed; keeping its container", "job_run", w.id, "err", err)
		return
	}
	if final != nil {
		if err := w.m.writeFinal(w.id, *final); err != nil {
			w.m.log.Warn("job run final status not recorded; keeping its container", "job_run", w.id, "err", err)
			return
		}
	}
	if err := driver.Remove(ctx, name); err != nil {
		w.m.log.Warn("exited job run container removal failed", "job_run", w.id, "err", err)
	}
}

// dropJobFiles removes run id's captured log and final status.
func (m *Manager) dropJobFiles(id string) {
	for _, suffix := range []string{jobLogSuffix, jobLogSuffix + ".tmp", jobFinalSuffix} {
		if path := m.jobFile(id, suffix); path != "" {
			_ = os.Remove(path)
		}
	}
}

// capturedLog opens the last lines (at most tail) of run id's captured
// log; ErrNoContainer when none was captured.
func (m *Manager) capturedLog(id string, tail int) (io.ReadCloser, error) {
	path := m.jobFile(id, jobLogSuffix)
	if path == "" {
		return nil, ErrNoContainer
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoContainer
	}
	if err != nil {
		return nil, err
	}
	if tail > 0 {
		lines := strings.SplitAfter(string(data), "\n")
		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		if len(lines) > tail {
			data = []byte(strings.Join(lines[len(lines)-tail:], ""))
		}
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

// sweepJobFiles removes the files of runs this agent does not hold: the
// orphan sweep's part for what a removed container leaves in the state
// directory.
func (m *Manager) sweepJobFiles(held map[string]bool) {
	if m.cfg.StateDir == "" {
		return
	}
	dir := filepath.Join(m.cfg.StateDir, "apps", "jobs")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		id, _, _ := strings.Cut(name, ".")
		if !proto.ValidAppJobRunID(id) || held[id] {
			continue
		}
		if strings.HasSuffix(name, jobLogSuffix) || strings.HasSuffix(name, jobLogSuffix+".tmp") || strings.HasSuffix(name, jobFinalSuffix) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}
