package conn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/libp2p/go-yamux/v5"

	"gpuworks.ai/gpuworks/internal/proto"
)

// Apps is the node's app instances as the connection serves them
// (*apps.Manager). It persists across reconnects, like Handlers; the
// connection hands it the app part of every desired state, the logs of an
// app instance, and while it lasts, a way to open gateway streams.
type Apps interface {
	// Capabilities are the app capabilities to offer in the hello; the
	// connection keeps those the runtime can back (validatedAppCaps).
	Capabilities() []string
	ApplySync(ctx context.Context, specs []proto.AppDesiredState, orphanCleanup bool)
	ApplyUpdate(specs []proto.AppDesiredState, removed []string)
	// BindGateway is handed the live connection's gateway stream opener, and
	// nil when the connection ends.
	BindGateway(open func(ctx context.Context, appID string) (net.Conn, error))
	StreamLogs(ctx context.Context, id string, follow bool, w io.Writer) error
}

// AppJobRuns is the node's job runs as the connection serves them
// (*apps.Manager), when the node's Apps runs them too: the job run part of
// every desired state. A full one is applied first, before the engine's
// instances: the cards the runs hold are then this agent's own by the time
// the engine's are known, and the card occupancy never reads a job's
// process as somebody else's.
type AppJobRuns interface {
	ApplyJobRunsSync(ctx context.Context, runs []proto.AppJobRun, orphanCleanup bool)
	ApplyJobRunsUpdate(runs []proto.AppJobRun, removed []string)
}

// WithApps makes the connection serve a, the node's app instances; without it
// the node offers no apps.
func (c *Conn) WithApps(a Apps) *Conn {
	c.apps = a
	return c
}

// appCaps are the app capabilities this connection advertises.
func (c *Conn) appCaps() []string {
	if c.apps == nil {
		return nil
	}
	return validatedAppCaps(runtimeName(c.handlers), c.apps.Capabilities())
}

// bindApps gives the app gateway endpoints this connection until the
// returned function takes it back.
func (c *Conn) bindApps() (unbind func()) {
	if c.apps == nil {
		return func() {}
	}
	c.apps.BindGateway(c.openGatewayStream)
	return func() { c.apps.BindGateway(nil) }
}

func (c *Conn) syncApps(ctx context.Context, ds proto.DesiredState) {
	if c.apps != nil {
		c.apps.ApplySync(ctx, ds.Apps, ds.OrphanCleanup)
	}
}

func (c *Conn) syncAppJobRuns(ctx context.Context, ds proto.DesiredState) {
	if jobs, ok := c.apps.(AppJobRuns); ok && c.apps != nil {
		jobs.ApplyJobRunsSync(ctx, ds.AppJobRuns, ds.OrphanCleanup)
	}
}

// AppWorkspaces is the node's workspaces as the connection serves them
// (*apps.Manager): the workspace part of every desired state, applied
// before the engine's instances like the job runs, so the cards a running
// workspace holds are this agent's own by the time the engine's are known.
type AppWorkspaces interface {
	ApplyWorkspacesSync(ctx context.Context, specs []proto.AppWorkspace)
	ApplyWorkspacesUpdate(specs []proto.AppWorkspace)
}

func (c *Conn) syncAppWorkspaces(ctx context.Context, ds proto.DesiredState) {
	if ws, ok := c.apps.(AppWorkspaces); ok && c.apps != nil {
		ws.ApplyWorkspacesSync(ctx, ds.AppWorkspaces)
	}
}

func (c *Conn) updateApps(su proto.StateUpdate) {
	if c.apps == nil {
		return
	}
	if ws, ok := c.apps.(AppWorkspaces); ok && len(su.AppWorkspaces) > 0 {
		ws.ApplyWorkspacesUpdate(su.AppWorkspaces)
	}
	if len(su.Apps) > 0 || len(su.RemovedApps) > 0 {
		c.apps.ApplyUpdate(su.Apps, su.RemovedApps)
	}
	if jobs, ok := c.apps.(AppJobRuns); ok && (len(su.AppJobRuns) > 0 || len(su.RemovedAppJobRuns) > 0) {
		jobs.ApplyJobRunsUpdate(su.AppJobRuns, su.RemovedAppJobRuns)
	}
}

// AppLogsAnswerer answers a logtail stream before its logs
// (proto.CapAppJobLogsAnswer, *apps.Manager).
type AppLogsAnswerer interface {
	StreamLogsAnswered(ctx context.Context, id string, follow bool, w io.Writer) error
}

// appLogs serves a logtail stream whose ref is an app instance ID or a job
// run ID; it reports false for any other ref, which the handlers serve. A
// stream whose header asks for an answer (LogAnswer) gets one first.
func (c *Conn) appLogs(ctx context.Context, hdr proto.StreamHeader, w io.Writer) bool {
	ref := hdr.Ref
	if c.apps == nil || (!proto.ValidAppID(ref) && !proto.ValidAppJobRunID(ref) && !proto.ValidAppWorkspaceID(ref)) {
		return false
	}
	if answerer, ok := c.apps.(AppLogsAnswerer); ok && hdr.LogAnswer {
		_ = answerer.StreamLogsAnswered(ctx, ref, true, w)
		return true
	}
	_ = c.apps.StreamLogs(ctx, ref, true, w)
	return true
}

// gatewayReattachWait bounds how long an app connection waits for the data
// lane to (re)attach before it is refused. It matches the server's wait for
// its own data streams (ADR 0024); a variable so tests can shorten it.
var gatewayReattachWait = 5 * time.Second

// gatewayLanePoll is how often a gateway stream waiting for the data lane
// looks for it again.
var gatewayLanePoll = 25 * time.Millisecond

// ErrDataLaneUnavailable: this connection runs a data lane, and none was
// attached within the reattach wait. A gateway stream never falls back to
// ctrl.
var ErrDataLaneUnavailable = errors.New("data lane unavailable")

// openGatewayStream opens a gateway stream for one connection an app made to
// its node-local gateway endpoint and writes its header; the caller then
// copies bytes both ways. A connection that expects a data lane (the same
// expectation telemetry routes by) uses only the data lane: while it is not
// attached, not yet or dropped, the call waits up to gatewayReattachWait and
// then fails with ErrDataLaneUnavailable, never falling back to ctrl (ADR
// 0024). A single-lane connection (an old server, --data-lane=false) uses
// its one session.
func (c *Conn) openGatewayStream(ctx context.Context, appID string) (net.Conn, error) {
	hdr := proto.StreamHeader{Kind: proto.StreamGateway, Ref: appID}
	if !c.expectsDataLane() {
		if c.ysess == nil {
			return nil, errors.New("not connected")
		}
		return openStreamWithHeader(ctx, c.ysess, hdr)
	}
	deadline := time.NewTimer(gatewayReattachWait)
	defer deadline.Stop()
	poll := time.NewTicker(gatewayLanePoll)
	defer poll.Stop()
	for {
		if sess, attached := c.dataLane(); attached {
			stream, err := openStreamWithHeader(ctx, sess, hdr)
			if err == nil {
				return stream, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var headerErr *headerWriteError
			if !errors.As(err, &headerErr) && !sess.IsClosed() {
				// The session is alive (a stream limit, say): the error is
				// this stream's own, not a dead lane.
				return nil, err
			}
			// A dead lane: drop it, so its serving loop ends and the lane
			// reconnects, and wait for the next one.
			c.clearDataSess(sess)
		}
		select {
		case <-poll.C:
		case <-deadline.C:
			return nil, ErrDataLaneUnavailable
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// expectsDataLane reports whether this connection's data-plane traffic
// belongs on a data lane (see telemetry.begin).
func (c *Conn) expectsDataLane() bool {
	c.tel.mu.Lock()
	defer c.tel.mu.Unlock()
	return c.tel.expectData
}

// headerWriteError: the stream opened but its header could not be written.
// yamux sends without waiting for the peer, so this is the one sign of a
// dead session on this path and is taken as one.
type headerWriteError struct{ err error }

func (e *headerWriteError) Error() string { return "write stream header: " + e.err.Error() }
func (e *headerWriteError) Unwrap() error { return e.err }

func openStreamWithHeader(ctx context.Context, sess *yamux.Session, hdr proto.StreamHeader) (net.Conn, error) {
	stream, err := sess.OpenStream(ctx)
	if err != nil {
		return nil, fmt.Errorf("open %s stream: %w", hdr.Kind, err)
	}
	line, err := json.Marshal(hdr)
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	if _, err := stream.Write(append(line, '\n')); err != nil {
		_ = stream.Reset()
		return nil, &headerWriteError{err: err}
	}
	return stream, nil
}
