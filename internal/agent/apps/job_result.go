package apps

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// A job run's result file (docs/reference/app-format.md "Result file"): the
// agent gives the container a directory of its own, bound at
// proto.AppJobResultDir, and tells the job where to write in EnvResultFile;
// once the container exited it reads the file, bounded, and sends it with
// the run's final status. The server checks it; the agent only bounds it.

// EnvResultFile is the environment variable naming the file a job may
// write its result to.
const EnvResultFile = "GPUWORKS_RESULT_FILE"

// jobResultDir is the host directory of run id's result file; "" without a
// state directory (the run then gets none).
func (m *Manager) jobResultDir(id string) string {
	if m.cfg.StateDir == "" {
		return ""
	}
	dir, err := filepath.Abs(filepath.Join(m.cfg.StateDir, "apps", "jobs", id+".result"))
	if err != nil {
		return ""
	}
	return dir
}

// prepareJobResult creates the run's result directory, writable by
// whatever user the job runs as, and binds it into ws with the variable
// that names the file. A directory left from an earlier attempt is
// emptied: a result is only ever this container's.
func (m *Manager) prepareJobResult(id string, ws *runtime.WorkloadSpec) error {
	dir := m.jobResultDir(id)
	if dir == "" {
		return nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// The job's user is the image's, not the agent's: the directory is
	// the container's own, so anyone in it may write there.
	if err := os.Chmod(dir, 0o777); err != nil { //nolint:gosec // the directory holds nothing but what the job writes
		return err
	}
	ws.Mounts = append(ws.Mounts, runtime.Mount{Source: dir, Target: proto.AppJobResultDir})
	if ws.Env == nil {
		ws.Env = map[string]string{}
	}
	ws.Env[EnvResultFile] = proto.AppJobResultDir + "/" + proto.AppJobResultName
	return nil
}

// readJobResult reads the run's result file once its container exited:
// the file (nil when the job wrote none), or why it is not sent
// (proto.AppJobResultTooLarge, proto.AppJobResultUnreadable).
func (m *Manager) readJobResult(id string) ([]byte, string) {
	dir := m.jobResultDir(id)
	if dir == "" {
		return nil, ""
	}
	path := filepath.Join(dir, proto.AppJobResultName)
	// The container owns the directory: the file must be a regular file
	// there, never a link out of it into the host, and still the same
	// file when it is opened.
	before, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ""
	}
	if err != nil || !before.Mode().IsRegular() {
		return nil, proto.AppJobResultUnreadable
	}
	// Non-blocking, so a pipe put in its place meanwhile cannot hold the
	// worker; it is then not the file Lstat saw and is refused.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, proto.AppJobResultUnreadable
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !os.SameFile(before, info) {
		return nil, proto.AppJobResultUnreadable
	}
	data, err := io.ReadAll(io.LimitReader(f, proto.AppJobResultMax+1))
	switch {
	case err != nil:
		return nil, proto.AppJobResultUnreadable
	case len(data) > proto.AppJobResultMax:
		return nil, proto.AppJobResultTooLarge
	}
	return data, ""
}

// dropJobResult removes the run's result directory.
func (m *Manager) dropJobResult(id string) {
	if dir := m.jobResultDir(id); dir != "" {
		_ = os.RemoveAll(dir)
	}
}
