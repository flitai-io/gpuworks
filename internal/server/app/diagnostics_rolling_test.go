package app

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/debuglog"
	"gpuworks.ai/gpuworks/internal/logging"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/diagnostics"
	"gpuworks.ai/gpuworks/internal/server/proxy"
	"gpuworks.ai/gpuworks/internal/server/proxy/storeplane"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestDiagnosticsCollectsTheFailedRequestAcrossLogRotationsWithoutADebugSession(t *testing.T) {
	data := t.TempDir()
	t.Setenv("SQLITE_TMPDIR", data)
	path := filepath.Join(data, "gpuworks-server.log")
	base := slog.New(slog.DiscardHandler)
	log, closeLog := logging.NewLogger(base, logging.FileOptions{Path: path, FileOnly: true, MaxBytes: 512, Keep: 4})
	t.Cleanup(closeLog)
	now := time.Now().UTC().Truncate(time.Second)
	emitOutside := func(at time.Time, marker string) {
		t.Helper()
		if err := log.Handler().Handle(t.Context(), slog.NewRecord(at, slog.LevelInfo, marker, 0)); err != nil {
			t.Fatal(err)
		}
	}
	emitOutside(now.Add(-time.Hour), "before-window")
	const prompt = "private-conversation-text"
	const reply = "private-upstream-response"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(raw), "fail-request") {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"message":"`+reply+`"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"`+reply+`"}}]}`)
	}))
	t.Cleanup(upstream.Close)
	st := newMonitorTestStore(t)
	node, err := st.RegisterNode("diagnostics-node", store.HashToken("node"), "diagnostics-node")
	if err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "test/model", Name: "test"})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := createDeployment(st, &store.Deployment{ModelID: model.ID, Name: "test", ServedName: "test", Engine: "vllm", NodeID: node.ID, State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&store.Instance{UUID: "test-instance", DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: 30000}); err != nil {
		t.Fatal(err)
	}
	key, err := st.CreateAPIKey("diagnostics", 0)
	if err != nil {
		t.Fatal(err)
	}
	gateway := proxy.New(storeplane.New(st), noServingNetworks{}, diagnosticsTestTunnel(upstream.Listener.Addr().String()), log, 0)
	t.Cleanup(gateway.Close)
	gateway.SetRequestRecorder(diagnostics.NewManager(filepath.Join(data, "diagnostics"), debuglog.New(log.Handler()), offlineNodes{}, diagnosticsScope{st}, log))
	handler := accessLogHandler(log, gateway.Handler())
	request := func(marker string, status int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"test","messages":[{"role":"user","content":"`+prompt+marker+`"}]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		id := out.Header().Get("X-Request-ID")
		if out.Code != status || id == "" || !strings.Contains(out.Body.String(), reply) {
			t.Fatalf("request status=%d id=%q response=%q", out.Code, id, out.Body.String())
		}
		return id
	}
	before := request("before", http.StatusOK)
	failed := request("fail-request", http.StatusServiceUnavailable)
	after := request("after", http.StatusOK)
	emitOutside(now.Add(time.Hour), "after-window")

	_, archive, err := CollectDiagnosticsOffline(t.Context(), OfflineDiagnosticsRequest{DataDir: data, LogFile: path,
		Store: st, WorkDir: t.TempDir(),
		Request: diagnostics.BundleRequest{From: now.Add(-time.Minute), To: time.Now()}}, base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatalf("expected a rotated generation: %v", err)
	}
	files := archiveFiles(t, archive)
	got := files["server/gpuworks-server.log"]
	copyRecord := `level=DEBUG msg="proxy response body copied" request_id=`
	first := strings.Index(got, copyRecord+before+" ")
	failure := strings.Index(got, copyRecord+failed+" ")
	last := strings.Index(got, copyRecord+after+" ")
	if first < 0 || failure <= first || last <= failure ||
		!strings.Contains(got[failure:last], "upstream_status=503") ||
		!strings.Contains(got[failure:last], " status=503 ") ||
		strings.Contains(got, "before-window") || strings.Contains(got, "after-window") {
		t.Fatalf("gateway records in the selected window:\n%s", got)
	}
	for name, content := range files {
		if strings.HasPrefix(name, "debug/") || strings.Contains(content, prompt) || strings.Contains(content, reply) {
			t.Fatalf("bundle unexpectedly captured the conversation in %s", name)
		}
	}
}

type diagnosticsTestTunnel string

func (addr diagnosticsTestTunnel) OpenTunnel(ctx context.Context, _, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", string(addr))
}
func (diagnosticsTestTunnel) Online(string) bool       { return true }
func (diagnosticsTestTunnel) Reconnecting(string) bool { return false }

func archiveFiles(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	out := map[string]string{}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		_, name, _ := strings.Cut(h.Name, "/")
		out[name] = string(body)
	}
}
