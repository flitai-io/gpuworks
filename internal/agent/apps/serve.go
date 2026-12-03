package apps

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// sandboxReclaimTimeout bounds one reclaim of leftover sandbox containers.
const sandboxReclaimTimeout = 2 * time.Minute

// Capabilities are the app capabilities this agent offers in its hello:
// CapApps always, CapAppsSandbox while the node can give a sandbox endpoint
// now, CapAppJobs, CapAppJobRanks, CapAppJobLogsAnswer, CapAppJobEndpoint
// and CapAppJobModels when it can grant
// a job its cards. The connection keeps only those its runtime can back.
func (m *Manager) Capabilities() []string {
	caps := []string{proto.CapApps}
	if ok, _ := m.sandboxSupport(); ok {
		caps = append(caps, proto.CapAppsSandbox)
	}
	if m.cfg.GrantDevices != nil {
		caps = append(caps, proto.CapAppJobs, proto.CapAppJobRanks, proto.CapAppJobLogsAnswer, proto.CapAppJobEndpoint, proto.CapAppJobModels)
	}
	if driver := m.driver(); m.cfg.GrantDevices != nil && m.cfg.ReportWorkspace != nil && runtime.RunsWorkspaces(driver) {
		caps = append(caps, proto.CapAppWorkspaces)
		if runtime.CommitsContainers(driver) {
			caps = append(caps, proto.CapAppWorkspaceSnapshots)
		}
	}
	return caps
}

// ApplySync applies the app part of a full desired state (SetDesiredFull).
// With orphanCleanup it also sweeps app containers of instances this agent
// does not hold and, in the background, the sandbox containers of instances
// that no longer ask for one. Both find their containers by a name or label
// any agent sharing this container runtime also uses, so like the instance
// sweep they run only when the server enables orphan cleanup: with it off a
// second agent cannot delete this node's apps or their running sandboxes. A
// stopped or removed instance still drops its own sandbox containers, by its
// own ID.
func (m *Manager) ApplySync(ctx context.Context, specs []proto.AppDesiredState, orphanCleanup bool) {
	m.SetDesiredFull(specs)
	if !orphanCleanup {
		return
	}
	m.reclaimInBackground()
	if err := m.CleanupOrphans(ctx); err != nil {
		m.log.Warn("app orphan container cleanup failed; leaked containers may remain", "err", err)
	}
}

// reclaimInBackground runs ReclaimSandboxes on its own goroutine: it speaks
// to the Docker daemon's socket directly, and a daemon that accepts but does
// not answer must not hold up the rest of the desired state. One reclaim
// runs at a time; a sync arriving meanwhile is covered by the next one.
func (m *Manager) reclaimInBackground() {
	if m.cfg.Sandbox == nil || !m.reclaiming.CompareAndSwap(false, true) {
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer m.reclaiming.Store(false)
		ctx, cancel := context.WithTimeout(m.ctx, sandboxReclaimTimeout)
		defer cancel()
		if err := m.ReclaimSandboxes(ctx); err != nil {
			m.log.Warn("app sandbox reclaim failed; leftover sandbox containers may remain", "err", err)
		}
	}()
}

// BindGateway hands the gateway endpoints the live server connection's
// stream opener; nil while there is none.
func (m *Manager) BindGateway(open Opener) { m.link.set(open) }

// StreamLogs writes the logs of an app instance's or a job run's container
// into w (the last 200 lines first), following them until ctx ends or the
// container does. A job run whose container exited and was removed is
// read from the log captured before the removal (the same answer codes).
func (m *Manager) StreamLogs(ctx context.Context, id string, follow bool, w io.Writer) error {
	rc, err := m.openLogs(ctx, id, follow)
	if err != nil {
		return err
	}
	return copyLogs(ctx, rc, w)
}

// StreamLogsAnswered is StreamLogs on a stream that asked for an answer
// first (proto.CapAppJobLogsAnswer): one AppLogsAnswer line, then, when it
// has no code, the logs. A container that does not exist is answered
// ErrorAppJobLogsNone rather than with the runtime's own words for it.
func (m *Manager) StreamLogsAnswered(ctx context.Context, id string, follow bool, w io.Writer) error {
	rc, err := m.openLogs(ctx, id, follow)
	var answer proto.AppLogsAnswer
	switch {
	case errors.Is(err, ErrNoContainer):
		answer.Code = proto.ErrorAppJobLogsNone
	case err != nil:
		answer.Code, answer.Message = proto.ErrorAppJobLogsUnavailable, err.Error()
	}
	line, _ := json.Marshal(answer)
	if _, werr := w.Write(append(line, '\n')); werr != nil || err != nil {
		if rc != nil {
			_ = rc.Close()
		}
		return errors.Join(err, werr)
	}
	return copyLogs(ctx, rc, w)
}

// ErrNoContainer: the container whose logs were asked for does not exist
// (never created, or removed).
var ErrNoContainer = errors.New("the container does not exist")

// openLogs opens the logs of the container of an app instance or a job run
// (this node's rank of it, jobContainer): the last 200 lines, then, with follow, what follows. A container the
// runtime does not know is ErrNoContainer, told by the runtime's typed
// status rather than by what its logs command prints.
func (m *Manager) openLogs(ctx context.Context, id string, follow bool) (io.ReadCloser, error) {
	var name string
	switch {
	case ValidID(id):
		name = ContainerName(id)
	case proto.ValidAppJobRunID(id):
		name = m.jobContainer(id)
	case proto.ValidAppWorkspaceID(id):
		name = WorkspaceContainerName(id)
	default:
		return nil, errors.New("not an app instance, job run or workspace id")
	}
	driver := m.driver()
	if driver == nil {
		return nil, errors.New("no container runtime is configured")
	}
	st, err := driver.Status(ctx, name)
	if err != nil {
		return nil, err
	}
	if !st.Exists {
		if proto.ValidAppJobRunID(id) {
			// An ended run's container is gone; its log was captured.
			return m.capturedLog(id, 200)
		}
		return nil, ErrNoContainer
	}
	return driver.Logs(ctx, name, follow, 200)
}

// copyLogs copies rc into w until either ends or ctx does, and closes rc.
func copyLogs(ctx context.Context, rc io.ReadCloser, w io.Writer) error {
	defer rc.Close()
	// Close the reader when the caller hangs up so a follow unblocks.
	stop := context.AfterFunc(ctx, func() { _ = rc.Close() })
	defer stop()
	_, err := io.Copy(w, rc)
	if ctx.Err() != nil {
		return nil
	}
	return err
}
