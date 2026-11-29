package openclaw

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResponseUsesOfficialAgentEndpointAndStableSession(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Method != "POST" {
			t.Errorf("unexpected route: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("X-OpenClaw-Session-Key") != "agent:main:workspace" {
			t.Error("unstable session key")
		}
		if r.Header.Get("Authorization") != "Bearer private-gateway-token" || r.Header.Get("e2b-traffic-access-token") != "traffic-token" {
			t.Error("missing internal authorization")
		}
		data, _ := io.ReadAll(r.Body)
		var got struct {
			Model  string `json:"model"`
			Input  string `json:"input"`
			Stream bool   `json:"stream"`
			User   string `json:"user"`
		}
		if e := json.Unmarshal(data, &got); e != nil {
			t.Fatal(e)
		}
		if got.Model != "openclaw:main" || got.Input != "make a file" || !got.Stream || got.User != "workspace" {
			t.Errorf("wrong agent request: %s", data)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\"}\n\n")
	}))
	defer gateway.Close()
	c := Client{HTTP: gateway.Client()}
	resp, e := c.Response(context.Background(), gateway.URL, "private-gateway-token", "traffic-token", "workspace", "make a file")
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	data, e := io.ReadAll(resp.Body)
	if e != nil || !strings.Contains(string(data), "response.completed") {
		t.Fatalf("lost SSE: %s %v", data, e)
	}
}
func TestResponseRejectsGatewayFailure(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "authentication denied", 401) }))
	defer gateway.Close()
	c := Client{HTTP: gateway.Client()}
	if _, e := c.Response(context.Background(), gateway.URL, "bad-token", "traffic", "workspace", "hello"); e == nil {
		t.Fatal("Gateway failure hidden")
	}
}
