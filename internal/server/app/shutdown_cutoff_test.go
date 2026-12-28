package app

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/proxy"
	"gpuworks.ai/gpuworks/internal/server/proxy/storeplane"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/uxrecord"
	"gpuworks.ai/gpuworks/internal/server/uxstore"
)

type syncLogBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncLogBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncLogBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type dialAddrHub struct{ addr string }

func (h dialAddrHub) OpenTunnel(ctx context.Context, _, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", h.addr)
}
func (dialAddrHub) Online(string) bool       { return true }
func (dialAddrHub) Reconnecting(string) bool { return false }

type emptyNetworks struct{}

func (emptyNetworks) ServingEndpoints() (map[string]network.ServingEndpoint, error) { return nil, nil }

func setupAppShutdownProxyFixture(t *testing.T, upstream http.Handler) (*App, *syncLogBuf, string, uint, func()) {
	t.Helper()
	upstreamSrv := httptest.NewServer(upstream)
	t.Cleanup(upstreamSrv.Close)

	var logs syncLogBuf
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	dir := t.TempDir()
	a, err := New(Config{
		Addr: "127.0.0.1:0", DataDir: dir, DBPath: dir + "/gpuworks.db",
		AdminUser: "admin", AdminPassword: "gpuworks-test-password-2026",
	}, log)
	if err != nil {
		t.Fatal(err)
	}
	origProxy := a.proxy
	t.Cleanup(func() {
		origProxy.Close()
		if err := a.Close(); err != nil {
			t.Errorf("app.Close: %v", err)
		}
	})

	model, err := a.store.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/cutoff", Revision: "main", Name: "cutoff-model"})
	if err != nil {
		t.Fatal(err)
	}
	node, err := a.store.RegisterNode("node-cutoff", store.HashToken("tok"), "node-cutoff")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := createDeployment(a.store, &store.Deployment{Name: "cutoff-model", ModelID: model.ID, NodeID: node.ID, ServedName: "cutoff-model", Engine: "vllm", State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.CreateInstance(&store.Instance{
		UUID: "cutoff-inst", DeploymentID: dep.ID, NodeID: node.ID,
		State: proto.InstRunning, APIPort: 30000, Ports: "[30000]",
	}); err != nil {
		t.Fatal(err)
	}
	apiKey, err := a.store.InTenant(store.DefaultTenantID).CreateAPIKey(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "cutoff-key", 0)
	if err != nil {
		t.Fatal(err)
	}

	px := proxy.New(storeplane.New(a.store), emptyNetworks{}, dialAddrHub{addr: strings.TrimPrefix(upstreamSrv.URL, "http://")}, log, 0)
	px.SetAccountant(a.proxyAcct)
	px.SetRequestSink(a.obs.UX().Observe)
	t.Cleanup(px.Close)
	a.proxy = px

	return a, &logs, apiKey, dep.ID, upstreamSrv.Close
}

// Regression test for GWKS-1274 end-to-end through App.stopRun:
// when httpShutdownGrace expires, stopRun cancels in-flight proxy requests and
// runs a second bounded http.Server.Shutdown before http.Server.Close so that:
//  1. An in-flight SSE stream flushes its SERVER_RESTARTING error event and
//     HTTP/1.1 chunked terminator cleanly (io.EOF, no connection reset),
//     records OutcomeTruncated / ResultInterrupted in uxstore, and logs
//     outcome=interrupted (not client_closed) in access logs.
//  2. A pre-header waiting request receives HTTP 503 SERVER_RESTARTING with
//     Retry-After: 10 and X-Gpuworks-Refusal: stopping cleanly (no reset/EOF),
//     records status=503 / OutcomeUpstreamError / ResultError in uxstore, and
//     logs outcome=interrupted (not client_closed) in access logs.
func TestAppStopRunForcedCutoffFlushesSSEAndPreHeader503Cleanly(t *testing.T) {
	prevGrace := httpShutdownGrace
	prevCutoff := forcedCutoffGrace
	httpShutdownGrace = 50 * time.Millisecond
	forcedCutoffGrace = 500 * time.Millisecond
	t.Cleanup(func() {
		httpShutdownGrace = prevGrace
		forcedCutoffGrace = prevCutoff
	})

	preHeaderEntered := make(chan struct{})
	releaseUpstream := make(chan struct{})
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"pre-header"`) {
			close(preHeaderEntered)
			select {
			case <-r.Context().Done():
			case <-releaseUpstream:
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"chunk1\"},\"finish_reason\":null}]}\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-releaseUpstream:
		}
	})

	a, logs, apiKey, depID, closeUpstream := setupAppShutdownProxyFixture(t, upstream)
	defer closeUpstream()
	defer close(releaseUpstream)

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := newTrackingListener(rawLn, serverconfig.Functions)
	lns := []*trackingListener{ln}
	defer closeAll(lns)

	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	workers := a.startBusinessWorkers(runCtx)
	tracked, waitRequests := trackRunRequests(runCtx, businessChain(nil, a.log, a.cfg.DataDir, a.proxy.Handler(), a.lifetime.forcedClose.Load))
	a.http = &http.Server{Handler: tracked, ConnContext: connFunctions}
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = a.http.Serve(ln)
	}()
	baseURL := "http://" + ln.Addr().String()

	// 1. Open an in-flight SSE stream and read its first chunk.
	sseReq, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/chat/completions",
		strings.NewReader(`{"model":"cutoff-model","stream":true,"messages":[{"role":"user","content":"sse"}]}`))
	sseReq.Header.Set("Content-Type", "application/json")
	sseReq.Header.Set("Authorization", "Bearer "+apiKey)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("open SSE: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", sseResp.StatusCode)
	}
	sseID := sseResp.Header.Get("X-Request-ID")
	sseReader := bufio.NewReader(sseResp.Body)
	firstLine, err := sseReader.ReadString('\n')
	if err != nil || !strings.Contains(firstLine, "chunk1") {
		t.Fatalf("first SSE line = %q err=%v", firstLine, err)
	}

	// 2. Open a pre-header waiting request and wait until upstream has it.
	preReq, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/chat/completions",
		strings.NewReader(`{"model":"cutoff-model","stream":true,"messages":[{"role":"user","content":"pre-header"}]}`))
	preReq.Header.Set("Content-Type", "application/json")
	preReq.Header.Set("Authorization", "Bearer "+apiKey)
	type preResult struct {
		resp *http.Response
		body []byte
		err  error
	}
	preDone := make(chan preResult, 1)
	go func() {
		resp, err := http.DefaultClient.Do(preReq)
		if err != nil {
			preDone <- preResult{err: err}
			return
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		preDone <- preResult{resp: resp, body: body, err: readErr}
	}()
	<-preHeaderEntered

	// 3. Trigger real App.stopRun while both requests are active; drain both
	// client reads concurrently so TCP buffers never stall.
	type sseResult struct {
		rest []byte
		err  error
	}
	sseDone := make(chan sseResult, 1)
	go func() {
		rest, err := io.ReadAll(sseReader)
		sseDone <- sseResult{rest: rest, err: err}
	}()

	cancelRun()
	a.stopRun(lns, waitRequests, workers, true)
	<-serveDone

	// Verify SSE client received clean EOF + SERVER_RESTARTING error event.
	gotSSE := <-sseDone
	if gotSSE.err != nil {
		t.Fatalf("SSE read error on forced shutdown (expected clean EOF after error frame): %v", gotSSE.err)
	}
	fullSSE := firstLine + string(gotSSE.rest)
	if !strings.Contains(fullSSE, "event: error\ndata: ") || !strings.Contains(fullSSE, proxy.ErrorServerRestarting) {
		t.Fatalf("SSE stream missing SERVER_RESTARTING error event:\n%q", fullSSE)
	}

	// Verify pre-header client received clean 503 SERVER_RESTARTING refusal.
	gotPre := <-preDone
	if gotPre.err != nil {
		t.Fatalf("pre-header client error (expected clean 503): %v", gotPre.err)
	}
	if gotPre.resp.StatusCode != http.StatusServiceUnavailable ||
		gotPre.resp.Header.Get("Retry-After") != "10" ||
		gotPre.resp.Header.Get(proto.RefusalHeader) != "stopping" ||
		!strings.Contains(string(gotPre.body), proxy.ErrorServerRestarting) {
		t.Fatalf("pre-header response = %d Retry-After=%q refusal=%q body=%s",
			gotPre.resp.StatusCode, gotPre.resp.Header.Get("Retry-After"), gotPre.resp.Header.Get(proto.RefusalHeader), gotPre.body)
	}
	preID := gotPre.resp.Header.Get("X-Request-ID")

	// Verify access logs recorded interrupted (and never client_closed / 499).
	outLogs := logs.String()
	if strings.Contains(outLogs, "client_closed") || strings.Contains(outLogs, "status=499") {
		t.Fatalf("forced shutdown access log misclassified request as client_closed:\n%s", outLogs)
	}
	if !strings.Contains(outLogs, "outcome=interrupted") {
		t.Fatalf("forced shutdown access log missing outcome=interrupted:\n%s", outLogs)
	}

	// Flush uxstore and verify persisted request records.
	if err := a.obs.UX().Sync(); err != nil {
		t.Fatalf("uxstore Sync: %v", err)
	}
	rows, _, err := a.obs.UX().Requests(context.Background(), uxstore.RequestQuery{DeploymentID: depID, Limit: 10})
	if err != nil {
		t.Fatalf("uxstore Requests: %v", err)
	}
	byID := map[string]uxrecord.Request{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	if r, ok := byID[sseID]; !ok || r.Status != http.StatusOK || r.Outcome != uxrecord.OutcomeTruncated || uxrecord.ResultOf(r) != uxrecord.ResultInterrupted {
		t.Fatalf("SSE uxrecord (%s) = %+v (found=%v), want 200/truncated/interrupted", sseID, r, ok)
	}
	if r, ok := byID[preID]; !ok || r.Status != http.StatusServiceUnavailable || r.Outcome != uxrecord.OutcomeUpstreamError || uxrecord.ResultOf(r) != uxrecord.ResultError {
		t.Fatalf("pre-header uxrecord (%s) = %+v (found=%v), want 503/upstream_error/error", preID, r, ok)
	}
}

// Regression test for GWKS-1287 end-to-end through serverAccessLog + Proxy:
// a client disconnecting before upstream headers arrive is logged by the
// access log as status=499 outcome=client_closed (NOT 502) and persisted in
// uxstore as status=0 / outcome=client_closed / result=client_closed.
func TestServerAccessLogWithProxyPreHeaderClientCancelLogs499ClientClosed(t *testing.T) {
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

	a, logs, apiKey, depID, closeUpstream := setupAppShutdownProxyFixture(t, upstream)
	defer closeUpstream()
	defer close(release)

	srv := httptest.NewServer(businessChain(nil, a.log, a.cfg.DataDir, a.proxy.Handler(), a.lifetime.forcedClose.Load))
	defer srv.Close()

	reqCtx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(reqCtx, http.MethodPost, srv.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"cutoff-model","stream":true,"messages":[{"role":"user","content":"bye"}]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	done := make(chan error, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		done <- err
	}()
	<-entered
	cancel()
	if err := <-done; err == nil {
		t.Fatal("expected canceled client request to return error")
	}

	// Wait briefly for server handler defer (access log + uxstore Observe) to finish.
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(logs.String(), `msg="http request"`) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	outLogs := logs.String()
	if !strings.Contains(outLogs, "status=499") || !strings.Contains(outLogs, "outcome=client_closed") {
		t.Fatalf("access log missing status=499 outcome=client_closed:\n%s", outLogs)
	}
	if strings.Contains(outLogs, "status=502") {
		t.Fatalf("access log unexpectedly recorded status=502:\n%s", outLogs)
	}

	if err := a.obs.UX().Sync(); err != nil {
		t.Fatalf("uxstore Sync: %v", err)
	}
	closedRows, _, err := a.obs.UX().Requests(context.Background(), uxstore.RequestQuery{
		DeploymentID: depID, Results: []uxrecord.Result{uxrecord.ResultClientClosed}, Limit: 10,
	})
	if err != nil {
		t.Fatalf("uxstore Requests(client_closed): %v", err)
	}
	if len(closedRows) != 1 || closedRows[0].Status != 0 || closedRows[0].Outcome != uxrecord.OutcomeClientClosed {
		t.Fatalf("uxstore client_closed rows = %+v, want 1 row with status=0 outcome=client_closed", closedRows)
	}
	errRows, _, err := a.obs.UX().Requests(context.Background(), uxstore.RequestQuery{
		DeploymentID: depID, Results: []uxrecord.Result{uxrecord.ResultError}, Limit: 10,
	})
	if err != nil {
		t.Fatalf("uxstore Requests(error): %v", err)
	}
	if len(errRows) != 0 {
		t.Fatalf("uxstore error rows = %+v, want 0", errRows)
	}
}
