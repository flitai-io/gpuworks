package proxy

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type memFile struct {
	bytes.Buffer
	closed bool
}

func (f *memFile) Close() error { f.closed = true; return nil }

// A debug session records a streamed request's whole exchange: the request
// as prepared by the gateway (with the usage the gateway asked for), the engine's
// bytes, the client's (without the usage event), and how it ended.
func TestDebugSessionRecordsTheRawExchange(t *testing.T) {
	upstream := &vllmUpstream{t: t}
	p, _, key, depID, closeUpstream := newAccountingProxy(t, upstream)
	defer closeUpstream()
	p.routes.rebuild()
	rec := &fileRecorder{dep: depID, files: map[string]*memFile{}}
	p.SetRequestRecorder(rec)

	client := `{"model":"omni","messages":[{"role":"user","content":"What is 17 plus 25?"}],"stream":true}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(client))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", "session=secret")
	out := httptest.NewRecorder()
	p.Handler().ServeHTTP(out, req)
	if out.Code != http.StatusOK {
		t.Fatalf("status %d", out.Code)
	}
	id := out.Header().Get("X-Request-ID")
	f := rec.files[id]
	if f == nil || !f.closed {
		t.Fatalf("no closed capture for %s: %v", id, rec.files)
	}
	var lines []map[string]any
	sc := bufio.NewScanner(bytes.NewReader(f.Bytes()))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("line %q: %v", sc.Text(), err)
		}
		lines = append(lines, m)
	}
	first, last := lines[0], lines[len(lines)-1]
	if first["t"] != "request" || !strings.HasPrefix(first["body"].(string), `{"stream_options":{"include_usage":true},`) ||
		strings.Contains(f.String(), "secret") || strings.Contains(f.String(), key) {
		t.Fatalf("request line = %v", first)
	}
	if lines[1]["t"] != "response" || lines[1]["status"] != float64(200) {
		t.Fatalf("response line = %v", lines[1])
	}
	var up, down strings.Builder
	for _, l := range lines {
		switch l["t"] {
		case "upstream":
			up.WriteString(l["data"].(string))
		case "client":
			down.WriteString(l["data"].(string))
		}
	}
	if !strings.Contains(up.String(), `"choices":[],"usage"`) || strings.Contains(down.String(), `"choices":[],"usage"`) || down.String() != out.Body.String() {
		t.Fatal("upstream must hold the usage event the client never saw, and client bytes must be what the client got")
	}
	if last["t"] != "end" || last["outcome"] != "ok" || last["status"] != float64(200) {
		t.Fatalf("end line = %v", last)
	}
	if last["observation_scope"] != "gateway" || last["finish_reason"] != "stop" {
		t.Fatalf("terminal gateway evidence = %v", last)
	}
	if last["read_error"] != nil || last["write_error"] != nil {
		t.Fatalf("successful response reported a copy failure: %v", last)
	}
	if n := strings.Count(f.String(), `"t":"end"`); n != 1 {
		t.Fatalf("%d end lines", n)
	}

	// Another deployment's requests are not recorded.
	rec.dep = depID + 1
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(client))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	out = httptest.NewRecorder()
	p.Handler().ServeHTTP(out, req)
	if rec.files[out.Header().Get("X-Request-ID")] != nil {
		t.Fatal("recorded a deployment the session does not cover")
	}
}

type fileRecorder struct {
	dep   uint
	files map[string]*memFile
}

func (r *fileRecorder) Begin(deploymentID uint, requestID string) io.WriteCloser {
	if deploymentID != r.dep {
		return nil
	}
	f := &memFile{}
	r.files[requestID] = f
	return f
}

func TestCaptureKeepsAuthorizedBodiesAndMasksMetadata(t *testing.T) {
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "session=privateResponseCookie")
		w.Header().Set("X-Vendor-Credential", "privateProviderSecret")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = io.WriteString(w, `{"answer":"authorized-reply"}`)
	})
	p, _, key, dep, done := newAccountingProxy(t, upstream)
	defer done()
	rec := &fileRecorder{dep: dep, files: map[string]*memFile{}}
	p.SetRequestRecorder(rec)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions?X-Amz-Signature=privateSignature&api_key=privateQueryKey", strings.NewReader(`{"model":"omni","prompt":"authorized-prompt"}`))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Cookie", "session=privateRequestCookie")
	req.Header.Set("X-Integration-Key", "privateCustomHeader")
	req.Header.Set("Content-Type", "application/json")
	out := httptest.NewRecorder()
	p.Handler()(out, req)
	if out.Code != 200 {
		t.Fatalf("status=%d", out.Code)
	}
	f := rec.files[out.Header().Get("X-Request-ID")]
	if f == nil {
		t.Fatal("missing capture")
	}
	for _, private := range []string{key, "privateSignature", "privateQueryKey", "privateRequestCookie", "privateResponseCookie", "privateCustomHeader", "privateProviderSecret"} {
		if strings.Contains(f.String(), private) {
			t.Fatalf("credential reached captured metadata")
		}
	}
	for _, want := range []string{"authorized-prompt", "authorized-reply", "application/json", `"query":"[redacted]"`} {
		if !strings.Contains(f.String(), want) {
			t.Fatalf("missing %s", want)
		}
	}
}

func TestCaptureSpillsLargeUnicodeBodyAndLeavesOversizeForwardingIntact(t *testing.T) {
	var calls atomic.Int32
	digests := make(chan [32]byte, 2)
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		h := sha256.New()
		if _, err := io.Copy(h, r.Body); err != nil {
			t.Error(err)
		}
		digests <- [32]byte(h.Sum(nil))
		_, _ = io.WriteString(w, "ok")
	})
	p, _, key, dep, done := newAccountingProxy(t, upstream)
	defer done()
	rec := &fileRecorder{dep: dep, files: map[string]*memFile{}}
	p.SetRequestRecorder(rec)
	for _, tc := range []struct {
		size      int
		truncated bool
	}{{bodyMemoryThreshold + 113, false}, {17 << 20, true}} {
		// Split through Unicode code points at the request recorder's chunk and spill boundaries.
		body := strings.Repeat("界😀\n<", tc.size/9)
		req := httptest.NewRequest(http.MethodPost, "/v1/upload?model=omni", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Authorization", "Bearer "+key)
		out := httptest.NewRecorder()
		p.Handler()(out, req)
		if out.Code != 200 {
			t.Fatalf("status=%d %s", out.Code, out.Body.String())
		}
		if got := <-digests; got != sha256.Sum256([]byte(body)) {
			t.Fatal("capture changed forwarded bytes")
		}
		f := rec.files[out.Header().Get("X-Request-ID")]
		if f == nil {
			t.Fatal("missing capture")
		}
		var event struct {
			Type   string `json:"t"`
			Body   string `json:"body"`
			Reason string `json:"reason"`
		}
		if err := json.NewDecoder(f).Decode(&event); err != nil {
			t.Fatal(err)
		}
		if tc.truncated {
			if event.Type != "truncated" || event.Reason != "request_limit" || len(event.Body) != 0 {
				t.Fatalf("invalid oversized capture event %s", event.Type)
			}
		} else if event.Type != "request" || event.Body != body {
			t.Fatalf("spilled request event %s has %d of %d bytes", event.Type, len(event.Body), len(body))
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("upstream got %d requests", calls.Load())
	}
}
