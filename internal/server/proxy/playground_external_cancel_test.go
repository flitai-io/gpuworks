package proxy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/proxy/storeplane"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

type externalCancelRecorder struct {
	*httptest.ResponseRecorder
	wroteHeader atomic.Bool
	shutdown    atomic.Bool
}

func (w *externalCancelRecorder) WriteHeader(code int) {
	w.wroteHeader.Store(true)
	w.ResponseRecorder.WriteHeader(code)
}

func (w *externalCancelRecorder) Write(p []byte) (int, error) {
	w.wroteHeader.Store(true)
	return w.ResponseRecorder.Write(p)
}

func (w *externalCancelRecorder) NoteServerShutdown() {
	w.shutdown.Store(true)
}

func setupExternalPlaygroundTest(t *testing.T, upstream http.Handler) (*Proxy, *auth.Secretbox, *store.AIConfig) {
	t.Helper()
	srv := httptest.NewServer(upstream)
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})

	st, err := store.Open(memdb.DSN(t, "playground_ext"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	box, err := auth.NewSecretbox("playground-ext-test-key")
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := box.Encrypt([]byte("sk-test"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := st.CreateAIConfig(&store.AIConfig{
		Name:    "Ext",
		Preset:  "openai",
		BaseURL: srv.URL + "/v1",
		APIKey:  encrypted,
		Model:   "gpt-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	p := New(storeplane.New(st), storeNetworks(st), nil, slog.New(slog.NewTextHandler(io.Discard, nil)), 0)
	t.Cleanup(p.Close)
	return p, box, cfg
}

// Client disconnect before external upstream headers arrive must not write a
// synthetic 502 so the access log records 499 / client_closed cleanly.
func TestServeExternalClientCancelWritesNothing(t *testing.T) {
	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	p, box, cfg := setupExternalPlaygroundTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case arrived <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := fmt.Sprintf(`{"model":"external:%d:gpt-test","messages":[{"role":"user","content":"hi"}]}`, cfg.ID)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/playground/v1/chat/completions", strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	rec := &externalCancelRecorder{ResponseRecorder: httptest.NewRecorder()}

	done := make(chan struct{})
	go func() {
		defer close(done)
		p.PlaygroundHandler(box)(rec, req)
	}()

	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("external upstream never received request")
	}
	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("PlaygroundHandler did not return after client cancel")
	}
	if rec.wroteHeader.Load() {
		t.Fatalf("client cancel wrote synthetic status=%d body=%q, want nothing written", rec.Code, rec.Body.String())
	}
	if rec.shutdown.Load() {
		t.Fatal("client cancel unexpectedly called NoteServerShutdown")
	}
}

// Forced server shutdown while an external playground request awaits headers
// must cut off via p.cutoff, note server shutdown on outer writers, and answer
// 503 SERVER_RESTARTING with Retry-After.
func TestServeExternalForcedShutdownAnswers503AndNotesShutdown(t *testing.T) {
	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	p, box, cfg := setupExternalPlaygroundTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case arrived <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() { close(release) })

	body := fmt.Sprintf(`{"model":"external:%d:gpt-test","messages":[{"role":"user","content":"hi"}]}`, cfg.ID)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/playground/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := &externalCancelRecorder{ResponseRecorder: httptest.NewRecorder()}

	done := make(chan struct{})
	go func() {
		defer close(done)
		p.PlaygroundHandler(box)(rec, req)
	}()

	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("external upstream never received request")
	}
	p.AbortInFlight(2 * time.Second)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("PlaygroundHandler did not return after AbortInFlight")
	}
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d body=%q, want 503", rec.Code, rec.Body.String())
	}
	if !rec.shutdown.Load() {
		t.Fatal("forced shutdown did not notify outer writer via NoteServerShutdown")
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("forced shutdown 503 missing Retry-After header")
	}
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	if payload.Error.Code != ErrorServerRestarting {
		t.Fatalf("error code = %q, want %q", payload.Error.Code, ErrorServerRestarting)
	}
}

// Mid-body forced shutdown over a real net/http.Server causes ReverseProxy to
// panic with http.ErrAbortHandler after closing resp.Body, unwinding past any
// code after rp.ServeHTTP. NoteServerShutdown must therefore fire inside the
// response body read wrapper before the panic unwinds.
func TestServeExternalMidBodyForcedShutdownNotesShutdownOverRealHTTPServer(t *testing.T) {
	release := make(chan struct{})
	p, box, cfg := setupExternalPlaygroundTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: first\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() { close(release) })

	var shutdownNoted atomic.Bool
	handlerDone := make(chan struct{}, 1)
	frontend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			select {
			case handlerDone <- struct{}{}:
			default:
			}
		}()
		rec := &serverShutdownRecorder{ResponseWriter: w, called: &shutdownNoted}
		p.PlaygroundHandler(box)(rec, r)
	}))
	t.Cleanup(func() {
		frontend.CloseClientConnections()
		frontend.Close()
	})

	body := fmt.Sprintf(`{"model":"external:%d:gpt-test","messages":[{"role":"user","content":"hi"}],"stream":true}`, cfg.ID)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, frontend.URL+"/api/v1/playground/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := frontend.Client().Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || line != "data: first\n" {
		t.Fatalf("first line = %q, %v", line, err)
	}

	p.AbortInFlight(2 * time.Second)
	_, _ = io.ReadAll(resp.Body)

	select {
	case <-handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("frontend handler did not finish after AbortInFlight")
	}
	if !shutdownNoted.Load() {
		t.Fatal("mid-body forced shutdown over real http.Server did not call NoteServerShutdown")
	}
}

type abortAfterWriteRecorder struct {
	*externalCancelRecorder
	onWrite func()
}

func (w *abortAfterWriteRecorder) Write(p []byte) (int, error) {
	n, err := w.externalCancelRecorder.Write(p)
	if w.onWrite != nil {
		w.onWrite()
	}
	return n, err
}

func (w *abortAfterWriteRecorder) Unwrap() http.ResponseWriter { return w.externalCancelRecorder }

// If an external response finishes streaming 200 OK cleanly and AbortInFlight
// flips p.cutoff.stopping() afterward before serveExternal returns, it must
// NOT falsely call NoteServerShutdown.
func TestServeExternalCleanCompletionBeforeAbortDoesNotNoteShutdown(t *testing.T) {
	p, box, cfg := setupExternalPlaygroundTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))

	body := fmt.Sprintf(`{"model":"external:%d:gpt-test","messages":[{"role":"user","content":"hi"}]}`, cfg.ID)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/playground/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	inner := &externalCancelRecorder{ResponseRecorder: httptest.NewRecorder()}
	var fired atomic.Bool
	rec := &abortAfterWriteRecorder{
		externalCancelRecorder: inner,
		onWrite: func() {
			if fired.CompareAndSwap(false, true) {
				// Simulate AbortInFlight firing right after the clean response
				// bytes are written, before serveExternal returns.
				p.cutoff.abort(0)
			}
		},
	}

	p.PlaygroundHandler(box)(rec, req)
	if inner.Code != http.StatusOK {
		t.Fatalf("status = %d body=%q, want 200", inner.Code, inner.Body.String())
	}
	if inner.shutdown.Load() {
		t.Fatal("clean completion followed by AbortInFlight falsely called NoteServerShutdown")
	}
}
