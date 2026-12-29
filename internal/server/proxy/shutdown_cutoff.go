package proxy

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

// errServerStopping is the cancel cause applied to in-flight proxied requests
// when the server's graceful HTTP shutdown window expires and remaining
// connections are about to be closed. Distinguishing it from a client's own
// context.Canceled keeps shutdown cutoffs out of OutcomeClientClosed.
var errServerStopping = errors.New("server stopping")

// shutdownCutoff coordinates cutting off in-flight proxied requests right
// before http.Server.Close tears down sockets. On the normal request path it
// spawns no goroutines: it registers a context.AfterFunc callback that fires
// only if AbortInFlight is called while the request is still running.
type shutdownCutoff struct {
	mu       sync.Mutex
	ctx      context.Context
	cancel   context.CancelCauseFunc
	active   atomic.Bool
	inFlight int
	drained  chan struct{}
}

func newShutdownCutoff() *shutdownCutoff {
	ctx, cancel := context.WithCancelCause(context.Background())
	return &shutdownCutoff{ctx: ctx, cancel: cancel}
}

// enter binds parent to this cutoff generation and tracks the request as
// in-flight until the returned release func runs.
func (c *shutdownCutoff) enter(parent context.Context) (context.Context, func()) {
	if c == nil {
		return parent, func() {}
	}
	c.mu.Lock()
	if c.active.Load() {
		c.mu.Unlock()
		reqCtx, cancel := context.WithCancelCause(parent)
		cancel(errServerStopping)
		return reqCtx, func() { cancel(nil) }
	}
	cutoffCtx := c.ctx
	c.inFlight++
	c.mu.Unlock()

	reqCtx, cancel := context.WithCancelCause(parent)
	stop := context.AfterFunc(cutoffCtx, func() { cancel(errServerStopping) })
	return reqCtx, func() {
		stop()
		cancel(nil)
		c.mu.Lock()
		c.inFlight--
		if c.inFlight == 0 && c.drained != nil {
			close(c.drained)
			c.drained = nil
		}
		c.mu.Unlock()
	}
}

// abort signals every in-flight proxied request that the server is stopping
// and waits up to wait for them to emit their terminating responses and record
// their outcomes before the caller closes the underlying sockets.
func (c *shutdownCutoff) abort(wait time.Duration) {
	c.mu.Lock()
	c.active.Store(true)
	cancel := c.cancel
	var drained chan struct{}
	if wait > 0 && c.inFlight > 0 {
		if c.drained == nil {
			c.drained = make(chan struct{})
		}
		drained = c.drained
	}
	c.mu.Unlock()

	cancel(errServerStopping)
	if drained == nil {
		return
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-drained:
	case <-timer.C:
	}
}

// resume opens a fresh cutoff generation after abort, for an App that runs
// again in the same process.
func (c *shutdownCutoff) resume() {
	c.mu.Lock()
	if c.active.Load() {
		c.ctx, c.cancel = context.WithCancelCause(context.Background())
		c.active.Store(false)
		c.drained = nil
	}
	c.mu.Unlock()
}

// stopping reports whether abort has fired for the current run.
func (c *shutdownCutoff) stopping() bool {
	return c != nil && c.active.Load()
}

// AbortInFlight signals every dispatched request that the server's graceful
// shutdown window has expired, giving active SSE streams up to wait to emit a
// terminating SERVER_RESTARTING error event and record OutcomeTruncated
// (result=interrupted) before the HTTP server closes sockets.
func (p *Proxy) AbortInFlight(wait time.Duration) {
	if p != nil && p.cutoff != nil {
		p.cutoff.abort(wait)
	}
}

// sseServerRestartFrame formats the terminating SSE error event sent when the
// server cuts off an in-flight text/event-stream response during shutdown.
func sseServerRestartFrame(tail []byte) []byte {
	prefix := ""
	if len(tail) > 0 && !bytes.HasSuffix(tail, []byte("\n\n")) && !bytes.HasSuffix(tail, []byte("\r\n\r\n")) {
		if tail[len(tail)-1] == '\n' {
			prefix = "\n"
		} else {
			prefix = "\n\n"
		}
	}
	body := apiErrorBody(ErrorServerRestarting, nil, 0)
	out := make([]byte, 0, len(prefix)+len("event: error\ndata: ")+len(body)+2)
	out = append(out, prefix...)
	out = append(out, "event: error\ndata: "...)
	out = append(out, body...)
	out = append(out, "\n\n"...)
	return out
}

func uncompressedEncoding(ce string) bool {
	ce = strings.TrimSpace(ce)
	return ce == "" || strings.EqualFold(ce, "identity")
}

type serverShutdownNoter interface{ NoteServerShutdown() }

// noteServerShutdown notifies outer response writers (such as the access log)
// that the server cut this request short during shutdown, so it is not logged
// as client_closed.
func noteServerShutdown(w http.ResponseWriter) {
	for w != nil {
		if noter, ok := w.(serverShutdownNoter); ok {
			noter.NoteServerShutdown()
		}
		unwrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}
		w = unwrapper.Unwrap()
	}
}

// handleProxyError is httputil.ReverseProxy's ErrorHandler, invoked when
// RoundTrip fails before any upstream response headers arrive.
func (p *Proxy) handleProxyError(w http.ResponseWriter, r *http.Request, err error) {
	ob, _ := r.Context().Value(obsKey).(*copyObservation)
	attrs := []any{"request_id", requestID(r), "method", r.Method, "path", r.URL.Path}
	if ob != nil {
		attrs = append(attrs, ob.targetAttrs()...)
	}
	attrs = append(attrs, "err", err)
	if cause := messages.Cause(err); cause != nil {
		// A cluster answer's text is fixed; what the database or
		// the network said is logged here, never sent.
		attrs = append(attrs, "cause", cause)
	}
	// Forced server shutdown cut off this request before upstream headers
	// arrived: answer 503 SERVER_RESTARTING while the socket is still open
	// and record OutcomeUpstreamError, never OutcomeClientClosed.
	if errors.Is(context.Cause(r.Context()), errServerStopping) || p.cutoff.stopping() {
		p.log.Warn("proxy request ended by server shutdown", attrs...)
		if ob != nil {
			ob.status = http.StatusServiceUnavailable
			ob.upstreamFailed = true
			ob.serverStopped = true
			ob.finish(err)
		}
		writeRefusal(w, r, refuseRetryable(ErrorServerRestarting, nil, restartRetryAfter, "stopping"))
		flushResponseWriter(w)
		return
	}
	// Client disconnected before upstream headers arrived: write no synthetic
	// 502 and record status=0 + OutcomeClientClosed so 5xx / server_errors /
	// quality.error stay unpolluted (ADR 0147, GWKS-1287).
	if errors.Is(r.Context().Err(), context.Canceled) {
		p.log.Debug("proxy client closed before response", attrs...)
		if ob != nil {
			ob.status = 0
			ob.upstreamFailed = true
			ob.clientGone = true
			ob.finish(err)
		}
		return
	}
	p.log.Warn("proxy upstream error", attrs...)
	// A detached data lane that did not reattach within the hub's wait budget
	// is a distinct, retryable condition, not a dead upstream: the node is
	// online and the tunnel will likely open on the very next attempt once the
	// agent's lane reconnects. Report it as 503 with a short Retry-After
	// instead of the generic 502; the retry transport (which already treats
	// every tunnelOpenError as retryable) still gets first chance to switch to
	// another instance when one exists. A refusal (nothing ran) answers with
	// its own code and wait.
	var clusterRefusal *messages.Refusal
	isRefusal := errors.As(err, &clusterRefusal)
	code := upstreamErrorCode(err)
	if probe := probeFrom(r.Context()); probe != nil && code == ErrorDataLaneUnavailable {
		probe.dataLaneUnavailable = true
	}
	status := gatewayErrors[code].status
	if isRefusal {
		status = http.StatusServiceUnavailable
	} else if status == http.StatusServiceUnavailable {
		params := map[string]any{"detail": err.Error()}
		clusterRefusal = messages.Retryable(
			code,
			dataLaneUnavailableRetryAfterSeconds*time.Second,
			params,
			renderGatewayMessage(gatewayErrors[code].template, params),
		).Because(upstreamRefusalReason(code))
		isRefusal = true
	}
	// RoundTrip failed before any response arrived (e.g. the tunnel dial
	// itself failed), so ModifyResponse never ran and the normal
	// countingBody-close accounting hook never fires. Close out the dispatch
	// here instead, classified as the status the client is about to receive.
	if ob != nil {
		ob.status = status
		ob.upstreamFailed = true
		ob.finish(err)
	}
	if isRefusal {
		writeClusterRefusal(w, r, clusterRefusal)
		return
	}
	writeAPIError(w, r, code, map[string]any{"detail": err.Error()})
}
