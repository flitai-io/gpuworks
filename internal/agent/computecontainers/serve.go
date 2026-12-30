package computecontainers

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	goruntime "runtime"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/netnsdial"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// sample reads the running container's CPU and memory at most once every
// StatsEvery, when the runtime reports them.
func (w *worker) sample(ctx context.Context, driver runtime.Driver, name string) {
	statser, ok := driver.(runtime.ContainerStatser)
	if !ok || (!w.statsAt.IsZero() && time.Since(w.statsAt) < w.m.cfg.StatsEvery) {
		return
	}
	w.statsAt = time.Now()
	cpu, mem, err := statser.ContainerStats(ctx, name)
	if err != nil {
		w.cpu, w.memory = nil, nil
		return
	}
	w.cpu, w.memory = &cpu, &mem
}

func hostPrivileged() bool { return goruntime.GOOS == "linux" && os.Geteuid() == 0 }

// Supported reports whether this node can run compute containers now: the agent is
// root on Linux, its runtime can start, commit and reach a container, and it
// enforces CPU and memory limits.
func (m *Manager) Supported(ctx context.Context) bool {
	return m.cfg.Privileged() && m.cfg.GrantDevices != nil && m.cfg.Report != nil && m.cfg.StateDir != "" &&
		runtime.RunsComputeContainers(m.cfg.Driver()) &&
		(m.cfg.ResourceLimits == nil || m.cfg.ResourceLimits(ctx) == "")
}

// DialTunnel connects to TCP port on the loopback inside the container of a
// compute container this manager looks after. The reply's code is empty exactly when
// the connection is returned.
func (m *Manager) DialTunnel(ctx context.Context, id string, port int) (net.Conn, proto.ComputeContainerTunnelReply) {
	refuse := func(code, message string) (net.Conn, proto.ComputeContainerTunnelReply) {
		return nil, proto.ComputeContainerTunnelReply{Code: code, Message: boundMessage(message)}
	}
	spec, ok := m.owned(id)
	pider, can := m.cfg.Driver().(runtime.InitPIDer)
	if !ok || !can || spec.Desired == proto.ComputeContainerDesiredDeleted {
		return refuse(proto.ErrorComputeContainerNotRunning, "the compute container does not run on this node")
	}
	name := ContainerName(id)
	pid, err := pider.InitPID(ctx, name)
	if err != nil {
		return refuse(proto.ErrorComputeContainerNotRunning, err.Error())
	}
	conn, err := m.cfg.Dial(ctx, pid, port, stillInit(ctx, pider, name, pid))
	switch {
	case errors.Is(err, netnsdial.ErrTargetGone):
		return refuse(proto.ErrorComputeContainerNotRunning, err.Error())
	case err != nil:
		return refuse(proto.ErrorComputeContainerPortRefused, err.Error())
	}
	return conn, proto.ComputeContainerTunnelReply{}
}

// stillInit asks, once a namespace of pid is held open, whether pid still is
// the container's first process, and not one the node gave to another process
// since it was asked.
func stillInit(ctx context.Context, pider runtime.InitPIDer, name string, pid int) func() error {
	return func() error {
		now, err := pider.InitPID(ctx, name)
		if err == nil && now != pid {
			err = errors.New("the container was restarted")
		}
		return err
	}
}

// shellCommand prefers bash and falls back to sh. No login shell, for the
// reason the SSH server's is none either (ccguest/sshd): a login would lose
// the image's PATH. Like the SSH server's, the shell and what runs in it give
// up the protection the container starts with (ccguest.OOMScoreAdj).
var shellCommand = []string{"/bin/sh", "-c", "echo 0 2>/dev/null >/proc/self/oom_score_adj; if [ -x /bin/bash ]; then exec /bin/bash; fi; exec /bin/sh"}

// TerminalSession is the command of a terminal in the container of the
// compute container ref names (its ID or its container's name), and what ends the
// session inside the container, nil when the runtime needs nothing.
func (m *Manager) TerminalSession(ctx context.Context, ref string) ([]string, func(context.Context) error, error) {
	id := strings.TrimPrefix(ref, proto.ComputeContainerPrefix)
	if _, ok := m.owned(id); !ok {
		return nil, nil, errors.New("no such compute container on this node")
	}
	switch d := m.cfg.Driver().(type) {
	case runtime.PTYSessionExecer:
		return d.ExecPTYSession(ctx, ContainerName(id), shellCommand)
	case runtime.PTYExecer:
		argv, err := d.ExecPTY(ctx, ContainerName(id), shellCommand)
		return argv, nil, err
	}
	return nil, nil, errors.New("this node's runtime does not support container terminals")
}

// StreamLogs writes the last 200 lines of a compute container's container and, with
// follow, what follows, until ctx or the container ends.
func (m *Manager) StreamLogs(ctx context.Context, id string, follow bool, out io.Writer) error {
	if _, ok := m.owned(id); !ok {
		return errors.New("no such compute container on this node")
	}
	rc, err := m.cfg.Driver().Logs(ctx, ContainerName(id), follow, 200)
	if err != nil {
		return err
	}
	defer rc.Close()
	stop := context.AfterFunc(ctx, func() { _ = rc.Close() })
	defer stop()
	_, err = io.Copy(out, rc)
	if ctx.Err() != nil {
		return nil
	}
	return err
}
