package portal

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/store"
)

type bufferedWireTransport struct {
	target *url.URL
	base   *http.Transport
}

func (t bufferedWireTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	copy := r.Clone(r.Context())
	u := *r.URL
	copy.URL = &u
	copy.URL.Scheme = t.target.Scheme
	copy.URL.Host = t.target.Host
	return t.base.RoundTrip(copy)
}

func bufferedWireBroker(t *testing.T, enabled bool, upstream http.Handler) (*http.Client, string, string) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.DB.Close() })
	ctx := context.Background()
	if err = db.CreateUser(ctx, store.User{ID: "owner", Email: "buffer@test", PasswordHash: []byte("hash")}); err != nil {
		t.Fatal(err)
	}
	ws := store.Workspace{ID: "workspace", UserID: "owner", DeploymentID: "42", Model: store.ModelSnapshot{Model: "bound-model", InstanceEpoch: "epoch"}}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if err = db.SaveLease(ctx, store.Lease{WorkspaceID: ws.ID, SandboxID: "sandbox", State: "running", BrokerGeneration: "generation", BrokerExpiresAt: time.Now().Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	host := httptest.NewServer(upstream)
	t.Cleanup(host.Close)
	target, _ := url.Parse(host.URL)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	t.Cleanup(transport.CloseIdleConnections)
	broker := &Broker{Store: db, Life: &app.Lifecycle{Store: db}, Secret: []byte("secret"), HostToken: "host-token", HostClient: &http.Client{Transport: bufferedWireTransport{target, transport}}}
	broker.SetBufferToolResponses(enabled)
	public := httptest.NewServer(broker)
	t.Cleanup(public.Close)
	return public.Client(), public.URL + "/v1/chat/completions", broker.Token(ws)
}

func bufferedWireRequest(t *testing.T, client *http.Client, address, token, body string) (int, string) {
	t.Helper()
	r, err := http.NewRequest("POST", address, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+token)
	response, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(data)
}

const bufferedToolRequest = `{"model":"untrusted","stream":true,"tools":[{"type":"function","function":{"name":"lookup"}}],"stream_options":{"include_usage":true},"messages":[]}`
const bufferedCompletion = `{"id":"chat-1","object":"chat.completion","created":42,"model":"bound-model","system_fingerprint":"fp","service_tier":"default","choices":[{"index":0,"message":{"role":"assistant","content":"answer","reasoning":"reason","reasoning_content":"thought","tool_calls":[{"id":"call-a","type":"function","function":{"name":"lookup","arguments":"{\"x\":1}"}},{"id":"call-b","type":"function","function":{"name":"second","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":7,"completion_tokens":9,"total_tokens":16}}`

func TestBrokerBufferedWireContract(t *testing.T) {
	for _, usage := range []bool{true, false} {
		t.Run(map[bool]string{true: "usage", false: "no-usage"}[usage], func(t *testing.T) {
			client, address, token := bufferedWireBroker(t, true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if string(body["stream"]) != "false" {
					t.Errorf("upstream stream=%s", body["stream"])
				}
				if _, ok := body["stream_options"]; ok {
					t.Error("stream_options reached nonstream upstream")
				}
				if string(body["model"]) != `"bound-model"` || r.URL.Path != "/v1/deployments/42/chat/completions" || r.Header.Get("X-Gpuworks-Instance-Epoch") != "epoch" || r.Header.Get("Authorization") != "Bearer host-token" {
					t.Error("deployment authorization not pinned")
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, bufferedCompletion)
			}))
			request := bufferedToolRequest
			if !usage {
				request = strings.Replace(request, `"include_usage":true`, `"include_usage":false`, 1)
			}
			status, body := bufferedWireRequest(t, client, address, token, request)
			if status != 200 {
				t.Fatalf("status %d: %s", status, body)
			}
			events := []map[string]any{}
			done := 0
			for _, line := range strings.Split(body, "\n") {
				if !strings.HasPrefix(line, "data: ") {
					continue
				}
				data := strings.TrimPrefix(line, "data: ")
				if data == "[DONE]" {
					done++
					continue
				}
				var event map[string]any
				if err := json.Unmarshal([]byte(data), &event); err != nil {
					t.Fatal(err)
				}
				events = append(events, event)
			}
			expected := 2
			if usage {
				expected++
			}
			if len(events) != expected || done != 1 {
				t.Fatalf("events=%d done=%d body=%s", len(events), done, body)
			}
			for _, event := range events {
				if event["id"] != "chat-1" || event["model"] != "bound-model" || event["created"] != float64(42) || event["system_fingerprint"] != "fp" || event["service_tier"] != "default" {
					t.Errorf("metadata lost: %v", event)
				}
			}
			choice := events[0]["choices"].([]any)[0].(map[string]any)
			delta := choice["delta"].(map[string]any)
			if delta["role"] != "assistant" || events[0]["object"] != "chat.completion.chunk" || choice["index"] != float64(0) || choice["finish_reason"] != nil {
				t.Error("payload is not a standard unfinished assistant delta")
			}
			if delta["content"] != "answer" || delta["reasoning"] != "reason" || delta["reasoning_content"] != "thought" {
				t.Errorf("content/reasoning lost: %v", delta)
			}
			calls := delta["tool_calls"].([]any)
			if len(calls) != 2 {
				t.Fatalf("tool count=%d", len(calls))
			}
			for index, raw := range calls {
				call := raw.(map[string]any)
				fn := call["function"].(map[string]any)
				wantID, wantName, wantArgs := "call-a", "lookup", `{"x":1}`
				if index == 1 {
					wantID, wantName, wantArgs = "call-b", "second", "{}"
				}
				if call["index"] != float64(index) || call["id"] != wantID || call["type"] != "function" || fn["name"] != wantName || fn["arguments"] != wantArgs {
					t.Errorf("tool fields lost: %v", call)
				}
			}
			finish := events[1]["choices"].([]any)[0].(map[string]any)
			if len(finish["delta"].(map[string]any)) != 0 {
				t.Error("finish chunk duplicated payload")
			}
			if finish["finish_reason"] != "tool_calls" {
				t.Errorf("finish=%v", finish)
			}
			for i, event := range events {
				value, present := event["usage"]
				if !usage && present && value != nil {
					t.Error("usage leaked despite include_usage=false")
				}
				if usage && i == 2 {
					if len(event["choices"].([]any)) != 0 || value.(map[string]any)["total_tokens"] != float64(16) {
						t.Error("usage event lost")
					}
				}
			}
		})
	}
}

func TestBrokerBufferedRejectsInvalidCompletion(t *testing.T) {
	cases := []struct {
		name, body       string
		status, expected int
	}{{"malformed", "{", 200, 502}, {"empty-choices", `{"id":"empty","object":"chat.completion","model":"bound-model","created":42,"choices":[]}`, 200, 502}, {"context", `{"error":{"message":"context limit","type":"invalid_request_error"}}`, 400, 400}, {"rate-limit", `{"error":{"message":"rate limited","type":"rate_limit_error"}}`, 429, 429}, {"oversized", strings.Repeat(" ", MaxBufferedCompletionBytes+1), 200, 502}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, address, token := bufferedWireBroker(t, true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			status, body := bufferedWireRequest(t, client, address, token, bufferedToolRequest)
			if tc.status != 200 && body != tc.body {
				t.Error("upstream error body changed")
			}
			if status != tc.expected || strings.Contains(body, "[DONE]") {
				t.Fatalf("invalid completion status=%d done=%v", status, strings.Contains(body, "[DONE]"))
			}
		})
	}
}

func TestBrokerNativeWireRemainsStreaming(t *testing.T) {
	const stream = "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"{}\"}}]},\"finish_reason\":null}]}\n\ndata: [DONE]\n\n"
	client, address, token := bufferedWireBroker(t, false, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		json.NewDecoder(r.Body).Decode(&body)
		if string(body["stream"]) != "true" || len(body["stream_options"]) == 0 {
			t.Error("native request changed")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, stream)
	}))
	status, body := bufferedWireRequest(t, client, address, token, bufferedToolRequest)
	if status != 200 || body != stream {
		t.Fatalf("native stream changed status=%d", status)
	}
}
