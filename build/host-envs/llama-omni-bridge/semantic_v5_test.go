package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestSemanticV5DetectionAndHelpers(t *testing.T) {
	cases := []struct {
		url    string
		proto  string
		wantV5 bool
		mode   string
	}{
		{"/v1/realtime?model=MiniCPM-o-5_5", "", false, "audio"},
		{"/v1/realtime?model=MiniCPM-o-5_5&mode=audio&ref_audio_lang=zh", "", true, "audio"},
		{"/v1/realtime?model=MiniCPM-o-5_5&mode=omni&ref_audio_lang=en", "", true, "omni"},
		{"/v1/realtime?mode=video", "", true, "omni"},
		{"/v1/realtime?protocol=semantic-v5", "", true, "audio"},
		{"/v1/realtime", "map.realtime", true, "audio"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.url, nil)
		if tc.proto != "" {
			req.Header.Set("Sec-WebSocket-Protocol", tc.proto)
		}
		if got := isSemanticV5Request(req); got != tc.wantV5 {
			t.Errorf("isSemanticV5Request(%q, %q) = %v, want %v", tc.url, tc.proto, got, tc.wantV5)
		}
		if got := semanticV5ModeFromRequest(req); got != tc.mode {
			t.Errorf("semanticV5ModeFromRequest(%q) = %q, want %q", tc.url, got, tc.mode)
		}
	}

	if getDefaultRefAudioB64() == "" {
		t.Fatalf("embedded default_ref_audio.wav must be non-empty")
	}

	// prepareSemanticV5Init: fc_duplex without audio segment injects default ref audio and unit_policy.
	raw := []byte(`{"type":"session.init","payload":{"protocol_version":"5","fc_duplex":true,"unit_policy":"strict","system":{"segments":[{"kind":"text","text":"sys"}]}}}`)
	out, err := prepareSemanticV5Init(raw, "omni", "RkFLRQ==")
	if err != nil {
		t.Fatalf("prepareSemanticV5Init: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	p := parsed["payload"].(map[string]any)
	if p["mode"] != "full_duplex" || p["input_mode"] != "omni" {
		t.Fatalf("mode/input_mode = %v/%v, want full_duplex/omni", p["mode"], p["input_mode"])
	}
	cfg := p["config"].(map[string]any)
	if cfg["unit_policy"] != "strict" {
		t.Fatalf("config.unit_policy = %v, want strict", cfg["unit_policy"])
	}
	segs := p["system"].(map[string]any)["segments"].([]any)
	if len(segs) != 3 {
		t.Fatalf("expected 3 system segments after ref audio injection, got %d: %v", len(segs), segs)
	}
	if p["tts_prompt_audio"].(map[string]any)["data"] != "RkFLRQ==" {
		t.Fatalf("unexpected tts_prompt_audio: %v", p["tts_prompt_audio"])
	}

	// rewriteSemanticV5Upstream
	rewritten, isClose := rewriteSemanticV5Upstream([]byte(`{"type":"input.tool_result","tool_call_id":"tc1","content":"ok"}`))
	if isClose || !strings.Contains(string(rewritten), `"type":"tool_result"`) {
		t.Fatalf("expected stripped tool_result, got isClose=%v out=%s", isClose, rewritten)
	}
	rewritten, isClose = rewriteSemanticV5Upstream([]byte(`{"type":"input.standalone_event","content":"hi","event_id":"typed-1"}`))
	if isClose || !strings.Contains(string(rewritten), `"type":"standalone_event"`) {
		t.Fatalf("expected stripped standalone_event, got isClose=%v out=%s", isClose, rewritten)
	}
	_, isClose = rewriteSemanticV5Upstream([]byte(`{"type":"session.close"}`))
	if !isClose {
		t.Fatalf("expected session.close to signal close")
	}
	appendRaw := []byte(`{"type":"input.append","input":{"input_id":"u1","audio_base64":"AAAA"}}`)
	unchanged, isClose := rewriteSemanticV5Upstream(appendRaw)
	if isClose || string(unchanged) != string(appendRaw) {
		t.Fatalf("input.append should pass through untouched")
	}
}

func TestSemanticV5EndToEndAndInfo(t *testing.T) {
	var (
		mu             sync.Mutex
		backendGotMsgs []map[string]any
	)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		c.SetReadLimit(16 * 1024 * 1024)
		defer c.CloseNow()
		ctx := r.Context()
		for {
			var msg map[string]any
			if err := wsjson.Read(ctx, c, &msg); err != nil {
				return
			}
			mu.Lock()
			backendGotMsgs = append(backendGotMsgs, msg)
			mu.Unlock()
			switch msg["type"] {
			case "session.init":
				_ = wsjson.Write(ctx, c, map[string]any{"type": "session.created", "session_id": "v5-s1"})
			case "input.append":
				_ = wsjson.Write(ctx, c, map[string]any{"type": "response.unit.started", "unit_index": 0, "input_id": "u1"})
				_ = wsjson.Write(ctx, c, map[string]any{"type": "response.tool_call.done", "tool_call_id": "tc1", "name": "delegate_task", "arguments": `{"message":"check weather"}`})
			case "tool_result":
				_ = wsjson.Write(ctx, c, map[string]any{"type": "response.spoken.delta", "delta": "Sunny today."})
			case "session.close":
				_ = wsjson.Write(ctx, c, map[string]any{"type": "session.closed", "reason": "done"})
				return
			}
		}
	}))
	defer backend.Close()

	bridge := newOmniBridge("MiniCPM-o-5_5", strings.TrimPrefix(backend.URL, "http://"))
	bridge.ready.Store(true)
	srv := httptest.NewServer(bridge.routes())
	defer srv.Close()

	// Check /v1/info
	resp, err := http.Get(srv.URL + "/v1/info")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("/v1/info status=%v err=%v", resp.StatusCode, err)
	}
	var infoBody map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&infoBody)
	resp.Body.Close()
	models := infoBody["models"].([]any)
	if len(models) != 1 || models[0].(map[string]any)["id"] != "MiniCPM-o-5_5" {
		t.Fatalf("unexpected /v1/info: %v", infoBody)
	}

	// Dial semantic-v5 as CPM-o-Desktop does (with ?model=...&mode=audio&ref_audio_lang=zh + map.realtime subprotocol)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/realtime?model=MiniCPM-o-5_5&mode=audio&ref_audio_lang=zh"
	c, wsResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{"map.realtime"},
	})
	if err != nil {
		t.Fatalf("dial semantic-v5: %v", err)
	}
	defer c.CloseNow()
	if got := wsResp.Header.Get("Sec-WebSocket-Protocol"); got != "map.realtime" {
		t.Fatalf("subprotocol = %q, want map.realtime", got)
	}

	var ev map[string]any
	// 1. Expect session.queue_done before init
	if err := wsjson.Read(ctx, c, &ev); err != nil || ev["type"] != "session.queue_done" {
		t.Fatalf("first event = %v err=%v, want session.queue_done", ev, err)
	}
	// 2. Concurrent client must receive local_model_busy
	c2, _, err := websocket.Dial(ctx, wsURL, nil)
	if err == nil {
		var busyEv map[string]any
		if err := wsjson.Read(ctx, c2, &busyEv); err != nil || busyEv["reason"] != "local_model_busy" {
			t.Fatalf("busy event = %v err=%v", busyEv, err)
		}
		_ = c2.CloseNow()
	}

	// 3. Send session.init (fc_duplex=true)
	if err := wsjson.Write(ctx, c, map[string]any{
		"type": "session.init",
		"payload": map[string]any{
			"protocol_version": "5",
			"fc_duplex":        true,
			"system":           map[string]any{"segments": []any{map[string]any{"kind": "text", "text": "hello"}}},
		},
	}); err != nil {
		t.Fatalf("write session.init: %v", err)
	}
	if err := wsjson.Read(ctx, c, &ev); err != nil || ev["type"] != "session.created" {
		t.Fatalf("second event = %v err=%v, want session.created", ev, err)
	}

	// 4. Send input.append -> receive tool_call -> send input.tool_result -> receive spoken.delta
	_ = wsjson.Write(ctx, c, map[string]any{"type": "input.append", "input": map[string]any{"input_id": "u1", "audio_base64": "AAAA", "sample_rate": 16000}})
	if err := wsjson.Read(ctx, c, &ev); err != nil || ev["type"] != "response.unit.started" {
		t.Fatalf("expected response.unit.started, got %v err=%v", ev, err)
	}
	if err := wsjson.Read(ctx, c, &ev); err != nil || ev["type"] != "response.tool_call.done" {
		t.Fatalf("expected response.tool_call.done, got %v err=%v", ev, err)
	}
	_ = wsjson.Write(ctx, c, map[string]any{"type": "input.tool_result", "tool_call_id": "tc1", "content": "25C sunny"})
	if err := wsjson.Read(ctx, c, &ev); err != nil || ev["type"] != "response.spoken.delta" || ev["delta"] != "Sunny today." {
		t.Fatalf("expected response.spoken.delta, got %v err=%v", ev, err)
	}

	// 5. Send session.close -> receive session.closed
	_ = wsjson.Write(ctx, c, map[string]any{"type": "session.close"})
	if err := wsjson.Read(ctx, c, &ev); err != nil || ev["type"] != "session.closed" {
		t.Fatalf("expected session.closed, got %v err=%v", ev, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(backendGotMsgs) < 3 {
		t.Fatalf("backend saw %d messages, want >=3", len(backendGotMsgs))
	}
	if backendGotMsgs[2]["type"] != "tool_result" {
		t.Fatalf("backend 3rd msg type = %v, want tool_result (input. stripped)", backendGotMsgs[2]["type"])
	}
}
