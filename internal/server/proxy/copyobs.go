package proxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/commandlog"
	"gpuworks.ai/gpuworks/internal/server/uxrecord"
)

// obsCtxKey carries the per-request copyObservation through the reverse-proxy
// request context so the ModifyResponse hook (which wraps the upstream body)
// and the response-writer wrapper (which counts client bytes) share one struct.
type obsCtxKey int

const obsKey obsCtxKey = 0

// copyObservation accumulates everything needed to detect and locate a
// mid-body truncation: the request id, the upstream's declared framing, the
// bytes actually streamed to the client, and the terminal read/write errors.
//
// httputil.ReverseProxy only invokes ErrorHandler before the response headers
// are written; once headers are out and the tunnel dies mid-copy the client
// silently receives a short body. This struct is populated across the copy and
// logged exactly once when the upstream body is closed, so a single greppable
// line names the layer that truncated.
type copyObservation struct {
	log             *slog.Logger
	requestID       string
	method          string
	path            string
	deploymentID    uint
	instanceUUID    string
	model           string
	currentInstance func() string
	started         time.Time

	// declaredLen is the upstream Content-Length, or -1 when the response is
	// chunked / has no declared length. status is the upstream status code.
	declaredLen int64
	status      int

	// onFinish, when set, is invoked exactly once from finish() with the
	// upstream status, the request's total duration and what the reply
	// contributed. It is how proxy request accounting (accounting.go) learns
	// that a dispatched request completed, without this package knowing
	// anything about accounting.
	onFinish func(status int, duration time.Duration, stats responseStats, outcome uxrecord.Outcome)

	// response observes the reply's first token and usage
	// (usage_observer.go); nil when the reply is not one to observe. Set in
	// ModifyResponse and fed by countingBody on the copying goroutine.
	response *responseObserver
	// reading and live are handed to the response observer: how the
	// deployment's replies are read and the request's in-flight entry.
	// injected says the gateway asked for usage, so the usage event it caused
	// is stripped.
	reading  replyReading
	live     *liveRequest
	injected bool
	// capture records the raw exchange during a debug session; nil otherwise.
	capture *exchangeCapture
	// pdCached is the prefill instance's prompt-cache figure, which the
	// decode reply reports instead of its own (cached_rewrite.go); only a
	// PD request whose prefill instance stated one has it.
	pdCached      uint64
	pdCachedKnown bool
	// firstByte is when the upstream's headers arrived. upstreamFailed,
	// clientGone and serverStopped record how a non-normal ending happened.
	firstByte        time.Time
	clientCtx        context.Context
	upstreamFailed   bool
	clientGone       bool
	serverStopped    bool
	isServerStopping func() bool
	onServerShutdown func()

	mu       sync.Mutex
	written  int64
	writeErr error
	logged   bool
}

// recordWrite accounts for bytes handed to the client and the first write error.
func (o *copyObservation) recordWrite(n int, err error) {
	o.mu.Lock()
	o.written += int64(n)
	if err != nil && o.writeErr == nil {
		o.writeErr = err
	}
	o.mu.Unlock()
}

// finish logs the copy outcome once. readErr is the terminal error observed
// reading the upstream body, or the transport error before response headers.
// A normal body EOF is clean; a pre-response transport EOF is a failure.
func (o *copyObservation) finish(readErr error) {
	o.mu.Lock()
	if o.logged {
		o.mu.Unlock()
		return
	}
	o.logged = true
	written := o.written
	writeErr := o.writeErr
	o.mu.Unlock()

	copyErr := readErr
	if copyErr != nil && errors.Is(copyErr, io.EOF) && !o.upstreamFailed {
		copyErr = nil
	}

	// A declared Content-Length that does not match the delivered bytes is a
	// truncation even when neither side surfaced an explicit error.
	lengthMismatch := o.declaredLen >= 0 && written != o.declaredLen
	truncated := copyErr != nil || writeErr != nil || lengthMismatch
	duration := time.Since(o.started)

	// Accounting is classified by the upstream status the client was told,
	// even when the copy itself was truncated or the client aborted
	// mid-stream: a client that opened an SSE stream and walked away still
	// received (and should be counted under) the 200 the upstream sent.
	serverStopped := o.serverStopped || (truncated && o.isServerStopping != nil && o.isServerStopping())
	if serverStopped && o.onServerShutdown != nil {
		o.onServerShutdown()
	}
	clientGone := o.clientGone || ((truncated || o.upstreamFailed) && !serverStopped && isClientCanceled(o.clientCtx))
	if clientGone {
		o.clientGone = true
	}
	stats := o.response.stats(!truncated)
	outcome := uxrecord.OutcomeOK
	switch {
	// A client that leaves once it has the reply's last event, before the
	// stream's terminator, received the whole reply.
	case !serverStopped && stats.ended && writeErr == nil && (errors.Is(copyErr, context.Canceled) || errors.Is(copyErr, errInstanceUnavailable)):
		truncated = false
	// Server forced shutdown cut off this request: never blame the client.
	case serverStopped && o.upstreamFailed:
		outcome = uxrecord.OutcomeUpstreamError
	case serverStopped:
		outcome = uxrecord.OutcomeTruncated
	case errors.Is(copyErr, errInstanceUnavailable):
		outcome = uxrecord.OutcomeUpstreamError
	// Pre-header failures classify strictly by whether the client left: a
	// genuine upstream context.Canceled while the client is still connected is
	// an upstream error, not client_closed.
	case o.upstreamFailed && clientGone:
		outcome = uxrecord.OutcomeClientClosed
	case o.upstreamFailed:
		outcome = uxrecord.OutcomeUpstreamError
	// A client that leaves mid-body cancels the request's context, so the read
	// of the upstream body usually fails before any write to the client does.
	// A genuine upstream context.Canceled while the client is still connected
	// is a truncation, not client_closed.
	case writeErr != nil, errors.Is(copyErr, context.Canceled) && clientGone:
		outcome = uxrecord.OutcomeClientClosed
	case truncated:
		outcome = uxrecord.OutcomeTruncated
	}
	if o.onFinish != nil {
		o.onFinish(o.status, duration, stats, outcome)
	}
	if o.capture != nil {
		end := map[string]any{"status": o.status, "outcome": outcome.String(), "copied_bytes": written, "duration_ms": duration.Seconds() * 1000,
			"observation_scope": "gateway", "finish_reason": stats.finishReason}
		if copyErr != nil {
			end["read_error"] = commandlog.DiagnosticText(copyErr.Error())
		}
		if writeErr != nil {
			end["write_error"] = commandlog.DiagnosticText(writeErr.Error())
		}
		o.capture.end(end)
	}
	// ErrorHandler already logged a pre-response failure. No response body
	// existed, so do not describe this as a completed or truncated body copy.
	if o.upstreamFailed {
		return
	}

	attrs := []any{
		"request_id", o.requestID,
		"method", o.method,
		"path", o.path,
	}
	attrs = append(attrs, o.targetAttrs()...)
	attrs = append(attrs,
		"upstream_status", o.status,
		"declared_length", o.declaredLen,
		"copied_bytes", written,
		"duration_ms", duration.Seconds()*1000,
	)
	if copyErr != nil {
		attrs = append(attrs, "copy_error", copyErr.Error())
	}
	if writeErr != nil {
		attrs = append(attrs, "write_error", writeErr.Error())
	}
	if truncated {
		o.log.Warn("proxy response body truncated", attrs...)
		return
	}
	o.log.Debug("proxy response body copied", attrs...)
}

// targetAttrs returns structured deployment/instance/model log attributes for
// correlating proxy upstream errors and body-copy records back to the routed
// deployment and instance.
func (o *copyObservation) targetAttrs() []any {
	if o == nil {
		return nil
	}
	var attrs []any
	if o.deploymentID > 0 {
		attrs = append(attrs, "deployment_id", o.deploymentID)
	}
	inst := o.instanceUUID
	if o.currentInstance != nil {
		if live := o.currentInstance(); live != "" {
			inst = live
		}
	}
	if inst != "" {
		attrs = append(attrs, "instance_uuid", inst)
	}
	if o.model != "" {
		attrs = append(attrs, "model", o.model)
	}
	return attrs
}

// countingResponseWriter counts bytes written to the client and captures the
// first client write error, delegating everything else (Flush, Hijack) so SSE
// streaming and WebSocket upgrades keep working.
type countingResponseWriter struct {
	http.ResponseWriter
	obs *copyObservation
	// firstByte, when set, runs before the first byte reaches the client.
	firstByte func()
}

func (w *countingResponseWriter) WriteHeader(status int) {
	w.fireFirstByte()
	w.ResponseWriter.WriteHeader(status)
}

func (w *countingResponseWriter) fireFirstByte() {
	if w.firstByte != nil {
		w.firstByte()
		w.firstByte = nil
	}
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	w.fireFirstByte()
	n, err := w.ResponseWriter.Write(p)
	w.obs.recordWrite(n, err)
	return n, err
}

// Unwrap lets net/http.ResponseController reach the underlying Flusher/Hijacker.
func (w *countingResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *countingResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *countingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := w.ResponseWriter.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, errHijackUnsupported
}

var errHijackUnsupported = errors.New("proxy: underlying ResponseWriter does not support hijacking")

// countingBody wraps the upstream response body, recording the terminal read
// error and closing exactly when the reverse proxy finishes the copy so the
// observation can be logged with final byte counts.
type countingBody struct {
	inner           io.ReadCloser
	obs             *copyObservation
	ctx             context.Context
	sseErrorFrame   bool
	tail            [4]byte
	tailLen         int
	errFrame        []byte
	errFramePos     int
	emittedErrFrame bool
	readErr         error
}

func (b *countingBody) isServerCutoff() bool {
	if b.ctx != nil && errors.Is(context.Cause(b.ctx), errServerStopping) {
		return true
	}
	return b.obs != nil && b.obs.isServerStopping != nil && b.obs.isServerStopping()
}

func (b *countingBody) recordTail(data []byte) {
	if len(data) >= len(b.tail) {
		copy(b.tail[:], data[len(data)-len(b.tail):])
		b.tailLen = len(b.tail)
		return
	}
	if b.tailLen+len(data) > len(b.tail) {
		shift := b.tailLen + len(data) - len(b.tail)
		copy(b.tail[:], b.tail[shift:b.tailLen])
		b.tailLen -= shift
	}
	copy(b.tail[b.tailLen:], data)
	b.tailLen += len(data)
}

// isClientCanceled reports whether ctx ended due to client cancellation rather
// than a deadline expiry or server forced shutdown.
func isClientCanceled(ctx context.Context) bool {
	return ctx != nil && errors.Is(ctx.Err(), context.Canceled) && !errors.Is(context.Cause(ctx), errServerStopping)
}

func (b *countingBody) clientContext() context.Context {
	if b.obs != nil && b.obs.clientCtx != nil {
		return b.obs.clientCtx
	}
	return b.ctx
}

func (b *countingBody) Read(p []byte) (int, error) {
	if b.emittedErrFrame {
		if b.errFramePos >= len(b.errFrame) {
			return 0, io.EOF
		}
		n := copy(p, b.errFrame[b.errFramePos:])
		b.errFramePos += n
		return n, nil
	}
	n, err := b.inner.Read(p)
	if n > 0 {
		b.obs.response.observe(p[:n])
		b.recordTail(p[:n])
	}
	if err != nil && !errors.Is(err, io.EOF) {
		if b.isServerCutoff() {
			b.obs.serverStopped = true
			b.readErr = errServerStopping
			if b.sseErrorFrame {
				b.emittedErrFrame = true
				b.errFrame = sseServerRestartFrame(b.tail[:b.tailLen])
				if n > 0 {
					return n, nil
				}
				m := copy(p, b.errFrame[b.errFramePos:])
				b.errFramePos += m
				return m, nil
			}
			return n, errServerStopping
		}
		if isClientCanceled(b.clientContext()) {
			b.obs.clientGone = true
		}
		b.readErr = err
	}
	return n, err
}

func (b *countingBody) Close() error {
	err := b.inner.Close()
	if b.readErr != nil && !b.obs.serverStopped && !b.isServerCutoff() && isClientCanceled(b.clientContext()) {
		b.obs.clientGone = true
	}
	b.obs.finish(b.readErr)
	return err
}
