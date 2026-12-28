package proxy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/proxy/storeplane"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/uxrecord"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// serverShutdownRecorder wraps an http.ResponseWriter to assert that the
// proxy notifies outer writers (such as the access log) when a request is cut
// short by forced server shutdown.
type serverShutdownRecorder struct {
	http.ResponseWriter
	called *atomic.Bool
}

func (w *serverShutdownRecorder) NoteServerShutdown() { w.called.Store(true) }
func (w *serverShutdownRecorder) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
func (w *serverShutdownRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Regression test for GWKS-1287: a client that disconnects before upstream
// response headers arrive must NOT be recorded as status=502 / result=error,
// must NOT bump 5xx error accounting or server_errors, and must NOT emit a
// WARN "proxy upstream error" log. Instead it records status=0,
// outcome=client_closed, result=client_closed, and releases in-flight counts.
func TestPreHeaderClientDisconnectRecordsClientClosedNot502(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(entered)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	buf := &syncBuffer{}
	p, apiKey, closeUpstream := newObservedProxy(t, upstream, buf)
	defer closeUpstream()
	defer close(release)
	acct := newAccountant(nil, 4, nil)
	p.SetAccountant(acct)

	recCh := make(chan uxrecord.Request, 1)
	p.SetRequestSink(func(r uxrecord.Request) { recCh <- r })

	front := httptest.NewServer(p.Handler())
	defer front.Close()

	reqCtx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(reqCtx, http.MethodPost, front.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"omni","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	errCh := make(chan error, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		errCh <- err
	}()

	<-entered
	cancel()
	if err := <-errCh; err == nil {
		t.Fatal("expected canceled client request to return an error")
	}

	var rec uxrecord.Request
	select {
	case rec = <-recCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for request record")
	}
	if rec.Status != 0 {
		t.Fatalf("rec.Status = %d, want 0 (no response headers sent)", rec.Status)
	}
	if rec.Outcome != uxrecord.OutcomeClientClosed {
		t.Fatalf("rec.Outcome = %v, want OutcomeClientClosed", rec.Outcome)
	}
	if got := uxrecord.ResultOf(rec); got != uxrecord.ResultClientClosed {
		t.Fatalf("ResultOf(rec) = %q, want %q", got, uxrecord.ResultClientClosed)
	}

	// Accounting must have released inflight and bumped neither 5xx nor 4xx.
	acct.mu.Lock()
	c := acct.counters[rec.DeploymentID]
	var c5xx, c4xx uint64
	var inflight int64
	if c != nil {
		c5xx = c.classTotals[class5xx]
		c4xx = c.classTotals[class4xx]
		inflight = c.inflight
	}
	acct.mu.Unlock()
	if c5xx != 0 || c4xx != 0 || inflight != 0 {
		t.Fatalf("accounting after pre-header client cancel: 5xx=%d 4xx=%d inflight=%d, want all 0", c5xx, c4xx, inflight)
	}

	// No spurious WARN "proxy upstream error" for a normal client cancel.
	if hasLogMsg(buf, "proxy upstream error") {
		t.Fatalf("unexpected WARN 'proxy upstream error' logged:\n%s", buf.String())
	}
}

// Regression test for GWKS-1274: when forced server shutdown cuts off an
// in-flight SSE stream (including with usage injection / usageStripper active),
// the client receives a terminating SSE error event with code SERVER_RESTARTING,
// the request record is classified as outcome=truncated / result=interrupted
// (NOT client_closed), and outer writers are notified via NoteServerShutdown.
func TestServerShutdownCutoffMidStreamSSEEmitsErrorFrameAndRecordsInterrupted(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reqBody   string
		firstBody string
	}{
		{
			name:      "plain SSE stream with complete event boundary",
			reqBody:   `{"model":"omni","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hi"}]}`,
			firstBody: "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"},\"finish_reason\":null}]}\n\n",
		},
		{
			name:      "vLLM usage-injected SSE stream through usageStripper",
			reqBody:   `{"model":"omni","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
			firstBody: "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"},\"finish_reason\":null}]}\n\n",
		},
		{
			name:      "SSE stream interrupted mid-line prepends event boundary",
			reqBody:   `{"model":"omni","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hi"}]}`,
			firstBody: "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"},\"finish_reason\":null}]}\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, tc.firstBody)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				select {
				case <-r.Context().Done():
				case <-release:
				}
			})
			buf := &syncBuffer{}
			p, apiKey, closeUpstream := newObservedProxy(t, upstream, buf)
			defer closeUpstream()
			defer close(release)

			recCh := make(chan uxrecord.Request, 1)
			p.SetRequestSink(func(r uxrecord.Request) { recCh <- r })

			var shutdownNoted atomic.Bool
			front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				p.Handler()(&serverShutdownRecorder{ResponseWriter: w, called: &shutdownNoted}, r)
			}))
			defer front.Close()

			req, _ := http.NewRequest(http.MethodPost, front.URL+"/v1/chat/completions", strings.NewReader(tc.reqBody))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+apiKey)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("client request: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}

			// Read the first line to prove the SSE stream is actively in flight.
			br := bufio.NewReader(resp.Body)
			firstLine, err := br.ReadString('\n')
			if err != nil || !strings.HasPrefix(firstLine, "data: ") {
				t.Fatalf("firstLine = %q err=%v", firstLine, err)
			}

			// Simulate forced shutdown after the 5s grace window expires.
			p.AbortInFlight(2 * time.Second)

			rest, readErr := io.ReadAll(br)
			if readErr != nil {
				t.Fatalf("reading remaining SSE body after shutdown cutoff: %v", readErr)
			}
			full := firstLine + string(rest)
			if !strings.Contains(full, "\n\nevent: error\ndata: ") {
				t.Fatalf("SSE stream missing clean terminating error event:\n%q", full)
			}
			// Extract and decode the error event's JSON payload.
			_, after, ok := strings.Cut(full, "event: error\ndata: ")
			if !ok {
				t.Fatalf("missing event: error frame in %q", full)
			}
			jsonLine, _, _ := strings.Cut(after, "\n")
			var payload struct {
				Error struct {
					Code    string `json:"code"`
					Type    string `json:"type"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(jsonLine), &payload); err != nil {
				t.Fatalf("unmarshal SSE error frame %q: %v", jsonLine, err)
			}
			if payload.Error.Code != ErrorServerRestarting || payload.Error.Type != typeServer {
				t.Fatalf("SSE error payload = %+v, want code=%s type=%s", payload.Error, ErrorServerRestarting, typeServer)
			}

			var rec uxrecord.Request
			select {
			case rec = <-recCh:
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for request record")
			}
			if rec.Status != http.StatusOK {
				t.Fatalf("rec.Status = %d, want 200", rec.Status)
			}
			if rec.Outcome != uxrecord.OutcomeTruncated {
				t.Fatalf("rec.Outcome = %v, want OutcomeTruncated (not OutcomeClientClosed)", rec.Outcome)
			}
			if got := uxrecord.ResultOf(rec); got != uxrecord.ResultInterrupted {
				t.Fatalf("ResultOf(rec) = %q, want %q", got, uxrecord.ResultInterrupted)
			}
			if !shutdownNoted.Load() {
				t.Fatal("outer response writer was not notified via NoteServerShutdown")
			}
		})
	}
}

// Regression test for GWKS-1274 (non-SSE stream): forced shutdown aborts the
// body copy without injecting SSE syntax into non-SSE bytes, and still records
// outcome=truncated / result=interrupted rather than client_closed.
func TestServerShutdownCutoffMidStreamNonSSEAbortsWithoutInjectingSSE(t *testing.T) {
	sent := make(chan struct{})
	release := make(chan struct{})
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("RAWBYTES"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		close(sent)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	buf := &syncBuffer{}
	p, apiKey, closeUpstream := newObservedProxy(t, upstream, buf)
	defer closeUpstream()
	defer close(release)

	recCh := make(chan uxrecord.Request, 1)
	p.SetRequestSink(func(r uxrecord.Request) { recCh <- r })

	front := httptest.NewServer(p.Handler())
	defer front.Close()

	req, _ := http.NewRequest(http.MethodPost, front.URL+"/v1/chat/completions", strings.NewReader(`{"model":"omni"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("client request: %v", err)
	}
	defer resp.Body.Close()

	<-sent
	prefix := make([]byte, len("RAWBYTES"))
	if _, err := io.ReadFull(resp.Body, prefix); err != nil {
		t.Fatalf("read prefix: %v", err)
	}

	p.AbortInFlight(2 * time.Second)

	rest, readErr := io.ReadAll(resp.Body)
	if readErr == nil {
		t.Fatalf("expected truncated read error on non-SSE abort, got clean EOF with %q", rest)
	}
	if strings.Contains(string(rest), "event: error") || strings.Contains(string(rest), ErrorServerRestarting) {
		t.Fatalf("non-SSE response must not receive SSE error text: %q", rest)
	}

	var rec uxrecord.Request
	select {
	case rec = <-recCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for request record")
	}
	if rec.Outcome != uxrecord.OutcomeTruncated || uxrecord.ResultOf(rec) != uxrecord.ResultInterrupted {
		t.Fatalf("non-SSE cutoff recorded outcome=%v result=%q, want truncated/interrupted", rec.Outcome, uxrecord.ResultOf(rec))
	}
}

// Regression test for GWKS-1274 (pre-header wait): when forced shutdown fires
// while a request is still waiting for upstream headers, the client receives
// 503 SERVER_RESTARTING with Retry-After and the record is outcome=upstream_error
// (result=error), NOT client_closed.
func TestServerShutdownCutoffPreHeaderReturns503ServerRestarting(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(entered)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	buf := &syncBuffer{}
	p, apiKey, closeUpstream := newObservedProxy(t, upstream, buf)
	defer closeUpstream()
	defer close(release)

	recCh := make(chan uxrecord.Request, 1)
	p.SetRequestSink(func(r uxrecord.Request) { recCh <- r })

	front := httptest.NewServer(p.Handler())
	defer front.Close()

	req, _ := http.NewRequest(http.MethodPost, front.URL+"/v1/chat/completions", strings.NewReader(`{"model":"omni","stream":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	respCh := make(chan *http.Response, 1)
	errCh := make(chan error, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			errCh <- err
			return
		}
		respCh <- resp
	}()

	<-entered
	p.AbortInFlight(2 * time.Second)

	var resp *http.Response
	select {
	case err := <-errCh:
		t.Fatalf("client request failed instead of receiving 503: %v", err)
	case resp = <-respCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for 503 response")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusServiceUnavailable ||
		resp.Header.Get("Retry-After") != "10" ||
		resp.Header.Get(proto.RefusalHeader) != "stopping" ||
		resp.Header.Get("Cache-Control") != "no-store" ||
		!strings.Contains(string(body), ErrorServerRestarting) {
		t.Fatalf("got status=%d Retry-After=%q refusal=%q cache=%q body=%s, want 503 SERVER_RESTARTING stopping refusal",
			resp.StatusCode, resp.Header.Get("Retry-After"), resp.Header.Get(proto.RefusalHeader), resp.Header.Get("Cache-Control"), body)
	}

	var rec uxrecord.Request
	select {
	case rec = <-recCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for request record")
	}
	if rec.Status != http.StatusServiceUnavailable || rec.Outcome != uxrecord.OutcomeUpstreamError || uxrecord.ResultOf(rec) != uxrecord.ResultError {
		t.Fatalf("pre-header shutdown record = status:%d outcome:%v result:%q, want 503/upstream_error/error",
			rec.Status, rec.Outcome, uxrecord.ResultOf(rec))
	}

	// Resuming (in-process restart via Start) clears the cutoff state.
	p.Start()
	if p.cutoff.stopping() {
		t.Fatal("Start() did not reset cutoff stopping state")
	}
}

type fixedErrorHub struct{ err error }

func (h fixedErrorHub) OpenTunnel(context.Context, string, string) (net.Conn, error) {
	return nil, h.err
}
func (fixedErrorHub) Online(string) bool       { return true }
func (fixedErrorHub) Reconnecting(string) bool { return false }

// Regression test: a genuine upstream context.Canceled or
// context.DeadlineExceeded while the client is STILL connected must NOT be
// misclassified as OutcomeClientClosed; it returns 502, records
// OutcomeUpstreamError / ResultError, and increments class5xx.
func TestPreHeaderUpstreamCancelAndDeadlineRecord502UpstreamError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"upstream context.Canceled with live client", context.Canceled},
		{"upstream context.DeadlineExceeded with live client", context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, err := store.Open(memdb.DSN(t, "proxy_up_err_"+strings.ReplaceAll(tc.name, " ", "_")), bus.New())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/omni", Revision: "main", Name: "omni"})
			if err != nil {
				t.Fatal(err)
			}
			node, err := st.RegisterNode("node-up-err", store.HashToken("node"), "node-up-err")
			if err != nil {
				t.Fatal(err)
			}
			dep, err := createDeployment(st, &store.Deployment{ModelID: model.ID, NodeID: node.ID, ServedName: "omni", Engine: "vllm", State: "active"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.CreateInstance(&store.Instance{
				UUID: "up-err-inst", DeploymentID: dep.ID, NodeID: node.ID,
				State: proto.InstRunning, APIPort: 30000, Ports: "[30000]",
			}); err != nil {
				t.Fatal(err)
			}
			apiKey, err := st.InTenant(store.DefaultTenantID).CreateAPIKey(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "proxy-up-err", 0)
			if err != nil {
				t.Fatal(err)
			}
			p := New(storeplane.New(st), storeNetworks(st), fixedErrorHub{err: tc.err}, slog.New(slog.NewTextHandler(io.Discard, nil)), 0)
			t.Cleanup(p.Close)
			acct := newAccountant(nil, 4, nil)
			p.SetAccountant(acct)
			recCh := make(chan uxrecord.Request, 1)
			p.SetRequestSink(func(r uxrecord.Request) { recCh <- r })

			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"omni"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+apiKey)
			rec := httptest.NewRecorder()
			p.Handler()(rec, req)

			if rec.Code != http.StatusBadGateway {
				t.Fatalf("status = %d, want 502", rec.Code)
			}
			got := <-recCh
			if got.Status != http.StatusBadGateway || got.Outcome != uxrecord.OutcomeUpstreamError || uxrecord.ResultOf(got) != uxrecord.ResultError {
				t.Fatalf("record = status:%d outcome:%v result:%q, want 502/upstream_error/error", got.Status, got.Outcome, uxrecord.ResultOf(got))
			}
			acct.mu.Lock()
			c := acct.counters[dep.ID]
			c5xx := uint64(0)
			inflight := int64(0)
			if c != nil {
				c5xx = c.classTotals[class5xx]
				inflight = c.inflight
			}
			acct.mu.Unlock()
			if c5xx != 1 || inflight != 0 {
				t.Fatalf("accounting: class5xx=%d inflight=%d, want 1/0", c5xx, inflight)
			}
		})
	}
}

// Regression test for usageStripper edge cases under forced shutdown:
//  1. Mid-line cutoff (no trailing '\n' at all) still prepends an SSE boundary
//     and delivers the SERVER_RESTARTING error event cleanly.
//  2. Post-finish_reason held-event cutoff releases the held finish event before
//     the SERVER_RESTARTING error event and records OutcomeTruncated.
func TestServerShutdownCutoffUsageStripperMidLineAndHeldFinish(t *testing.T) {
	for _, tc := range []struct {
		name         string
		firstBody    string
		wantContains string
	}{
		{
			name:         "mid-line without trailing newline",
			firstBody:    `data: {"choices":[{"index":0,"delta":{"content":"hi"}}`,
			wantContains: `"content":"hi"}}`,
		},
		{
			name:         "post-finish_reason held event awaiting usage",
			firstBody:    "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n",
			wantContains: `"finish_reason":"stop"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent := make(chan struct{})
			release := make(chan struct{})
			upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, tc.firstBody)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				close(sent)
				select {
				case <-r.Context().Done():
				case <-release:
				}
			})
			buf := &syncBuffer{}
			p, apiKey, closeUpstream := newObservedProxy(t, upstream, buf)
			defer closeUpstream()
			defer close(release)

			recCh := make(chan uxrecord.Request, 1)
			p.SetRequestSink(func(r uxrecord.Request) { recCh <- r })

			front := httptest.NewServer(p.Handler())
			defer front.Close()

			// No stream_options -> vLLM usage injection + usageStripper are active.
			req, _ := http.NewRequest(http.MethodPost, front.URL+"/v1/chat/completions",
				strings.NewReader(`{"model":"omni","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+apiKey)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("client request: %v", err)
			}
			defer resp.Body.Close()

			<-sent
			// Give the proxy time to read the chunk into usageStripper before cutoff.
			time.Sleep(30 * time.Millisecond)
			p.AbortInFlight(2 * time.Second)

			body, readErr := io.ReadAll(resp.Body)
			if readErr != nil {
				t.Fatalf("reading SSE body after cutoff: %v", readErr)
			}
			text := string(body)
			if !strings.Contains(text, tc.wantContains) {
				t.Fatalf("SSE body missing prior payload %q:\n%q", tc.wantContains, text)
			}
			if !strings.Contains(text, "\n\nevent: error\ndata: ") || !strings.Contains(text, ErrorServerRestarting) {
				t.Fatalf("SSE body missing boundary-aligned SERVER_RESTARTING frame:\n%q", text)
			}
			rec := <-recCh
			if rec.Outcome != uxrecord.OutcomeTruncated || uxrecord.ResultOf(rec) != uxrecord.ResultInterrupted {
				t.Fatalf("record outcome=%v result=%q, want truncated/interrupted", rec.Outcome, uxrecord.ResultOf(rec))
			}
		})
	}
}

// Playground SSE wraps the response writer with playgroundSSEHeartbeatWriter;
// Unwrap must expose the underlying writer so noteServerShutdown reaches it.
func TestPlaygroundSSEHeartbeatWriterUnwrapsToNoteServerShutdown(t *testing.T) {
	var called atomic.Bool
	base := &serverShutdownRecorder{ResponseWriter: httptest.NewRecorder(), called: &called}
	hbw := newPlaygroundSSEHeartbeatWriter(base, context.Background(), 0)
	defer hbw.Close()
	noteServerShutdown(hbw)
	if !called.Load() {
		t.Fatal("noteServerShutdown did not reach underlying writer through playgroundSSEHeartbeatWriter.Unwrap")
	}
}

// Unit test for shutdownCutoff defensive nil handling, concurrent
// enter/abort/resume safety under -race, and inFlight release across panics.
func TestShutdownCutoffNilConcurrencyAndPanicRelease(t *testing.T) {
	var nilCutoff *shutdownCutoff
	parent := context.Background()
	gotCtx, leave := nilCutoff.enter(parent)
	if gotCtx != parent {
		t.Fatal("nil shutdownCutoff.enter must return parent unchanged")
	}
	leave()

	c := newShutdownCutoff()
	// Panic inside a request handler must still release inFlight via defer.
	func() {
		defer func() { _ = recover() }()
		_, release := c.enter(context.Background())
		defer release()
		panic("boom")
	}()
	start := time.Now()
	c.abort(time.Second)
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("abort waited %v after panic-released inFlight, want immediate return", elapsed)
	}
	c.resume()

	// Concurrent enter/leave/abort/resume under -race.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				ctx, done := c.enter(context.Background())
				if errors.Is(context.Cause(ctx), errServerStopping) {
					done()
					continue
				}
				done()
			}
		})
	}
	wg.Go(func() {
		for range 10 {
			c.abort(5 * time.Millisecond)
			c.resume()
		}
	})
	wg.Wait()
}
