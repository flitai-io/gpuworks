package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestAudioPCMAndResample(t *testing.T) {
	in := []float32{0.0, 0.5, -0.5, 1.0, -1.0}
	pcm := float32ToPCM16(in)
	got := pcm16ToFloat32(pcm)
	if len(got) != len(in) {
		t.Fatalf("len=%d want %d", len(got), len(in))
	}
	for i := range in {
		if math.Abs(float64(got[i]-in[i])) > 0.001 {
			t.Fatalf("sample %d: got %f want %f", i, got[i], in[i])
		}
	}
	// 24 kHz -> 16 kHz (24000 samples -> 16000 samples)
	s24 := make([]float32, 24000)
	for i := range s24 {
		s24[i] = float32(math.Sin(2 * math.Pi * 440 * float64(i) / 24000.0))
	}
	s16 := resampleLinear(s24, 24000, 16000)
	if len(s16) != 16000 {
		t.Fatalf("resampled len=%d want 16000", len(s16))
	}
}

func makeTestWAV(t *testing.T, sampleRate int, samples []int16) []byte {
	t.Helper()
	dataSize := len(samples) * 2
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataSize))
	for _, s := range samples {
		_ = binary.Write(&buf, binary.LittleEndian, s)
	}
	return buf.Bytes()
}

func TestWAVDecodeAndNormalizeChatMessages(t *testing.T) {
	wav := makeTestWAV(t, 24000, make([]int16, 2400))
	msgs := []json.RawMessage{
		json.RawMessage(`{"role":"user","content":[{"type":"text","text":"hi"},{"type":"input_audio","input_audio":{"data":"` + base64.StdEncoding.EncodeToString(wav) + `","format":"wav"}}]}`),
	}
	norm, err := normalizeChatMessages(msgs)
	if err != nil {
		t.Fatalf("normalizeChatMessages: %v", err)
	}
	parts := norm[0]["content"].([]any)
	audioPart := parts[1].(map[string]any)
	if audioPart["type"] != "audio" {
		t.Fatalf("type=%v want audio", audioPart["type"])
	}
	f32, err := base64ToFloat32(audioPart["data"].(string))
	if err != nil || len(f32) != 1600 {
		t.Fatalf("decoded len=%d err=%v want 1600", len(f32), err)
	}

	// Reject pathological sample rates that would cause OOM memory amplification
	badRateWAV := makeTestWAV(t, 1, make([]int16, 100))
	if _, err := wavToFloat32Mono16k(badRateWAV); err == nil {
		t.Fatalf("expected error for sampleRate=1 WAV, got nil")
	}

	// Scrub NaN/Inf in IEEE float32 WAV
	var f32Buf bytes.Buffer
	f32Buf.WriteString("RIFF")
	_ = binary.Write(&f32Buf, binary.LittleEndian, uint32(36+12))
	f32Buf.WriteString("WAVEfmt ")
	_ = binary.Write(&f32Buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&f32Buf, binary.LittleEndian, uint16(3)) // IEEE float
	_ = binary.Write(&f32Buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&f32Buf, binary.LittleEndian, uint32(16000))
	_ = binary.Write(&f32Buf, binary.LittleEndian, uint32(16000*4))
	_ = binary.Write(&f32Buf, binary.LittleEndian, uint16(4))
	_ = binary.Write(&f32Buf, binary.LittleEndian, uint16(32))
	f32Buf.WriteString("data")
	_ = binary.Write(&f32Buf, binary.LittleEndian, uint32(12))
	for _, v := range []float32{float32(math.NaN()), float32(math.Inf(1)), 0.5} {
		_ = binary.Write(&f32Buf, binary.LittleEndian, math.Float32bits(v))
	}
	f32Out, err := wavToFloat32Mono16k(f32Buf.Bytes())
	if err != nil || len(f32Out) != 3 {
		t.Fatalf("float32 WAV decode err=%v len=%d", err, len(f32Out))
	}
	if f32Out[0] != 0 || f32Out[1] != 0 || math.Abs(float64(f32Out[2]-0.5)) > 1e-5 {
		t.Fatalf("expected NaN/Inf scrubbed to 0, got %v", f32Out)
	}
}

func TestPrepareModelLayoutNestedAndFlat(t *testing.T) {
	tmp := t.TempDir()
	modelFile := filepath.Join(tmp, "target", "MiniCPM-o-5_5-Q4_K_M.gguf")
	_ = os.MkdirAll(filepath.Dir(modelFile), 0o755)
	_ = os.WriteFile(modelFile, []byte("gguf"), 0o644)

	visNested := filepath.Join(tmp, "vis-mount", "vision")
	_ = os.MkdirAll(visNested, 0o755)
	_ = os.WriteFile(filepath.Join(visNested, "v.gguf"), []byte("v"), 0o644)

	audFlat := filepath.Join(tmp, "aud-mount")
	_ = os.MkdirAll(audFlat, 0o755)
	_ = os.WriteFile(filepath.Join(audFlat, "a.gguf"), []byte("a"), 0o644)

	staged, cleanDir, err := prepareModelLayout(modelFile, filepath.Join(tmp, "vis-mount"), audFlat, "", "")
	if err != nil {
		t.Fatalf("prepareModelLayout: %v", err)
	}
	defer os.RemoveAll(cleanDir)

	if _, err := os.Stat(filepath.Join(filepath.Dir(staged), "vision", "v.gguf")); err != nil {
		t.Fatalf("nested vision link missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(staged), "audio", "a.gguf")); err != nil {
		t.Fatalf("flat audio link missing: %v", err)
	}
}

func startMockOmniBackend(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "engine": "comni"})
	})
	mux.HandleFunc("/v1/stream/omni_init", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})
	mux.HandleFunc("/backend", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		c.SetReadLimit(16 * 1024 * 1024)
		defer c.CloseNow()
		ctx := r.Context()
		var initMsg map[string]any
		if err := wsjson.Read(ctx, c, &initMsg); err != nil {
			return
		}
		payload, _ := initMsg["payload"].(map[string]any)
		mode, _ := payload["mode"].(string)
		_ = wsjson.Write(ctx, c, map[string]any{"type": "session.created", "session_id": "s1", "mode": mode})

		unitCount := 0
		for {
			var msg map[string]any
			if err := wsjson.Read(ctx, c, &msg); err != nil {
				return
			}
			if msg["type"] == "session.close" {
				_ = wsjson.Write(ctx, c, map[string]any{"type": "session.closed", "session_id": "s1"})
				return
			}
			if msg["type"] != "input.append" {
				continue
			}
			if mode == "turn_based" {
				_ = wsjson.Write(ctx, c, map[string]any{"type": "response.output.delta", "kind": "text", "text": "Hello "})
				_ = wsjson.Write(ctx, c, map[string]any{"type": "response.output.delta", "kind": "text", "text": "Mac!"})
				_ = wsjson.Write(ctx, c, map[string]any{"type": "response.done", "text": "Hello Mac!", "metrics": map[string]any{"n_tokens": 2}})
				continue
			}
			unitCount++
			if unitCount == 1 {
				_ = wsjson.Write(ctx, c, map[string]any{"type": "response.output.delta", "kind": "text", "text": "Hi there"})
				audioF32 := make([]float32, 2400)
				audioF32[0] = 0.25
				_ = wsjson.Write(ctx, c, map[string]any{"type": "response.output.delta", "kind": "audio", "audio": float32ToBase64(audioF32)})
				_ = wsjson.Write(ctx, c, map[string]any{"type": "response.done", "text": "Hi there"})
			} else {
				_ = wsjson.Write(ctx, c, map[string]any{"type": "response.output.delta", "kind": "listen"})
			}
		}
	})
	return httptest.NewServer(mux)
}

func TestBridgeHealthModelsChatAndRealtime(t *testing.T) {
	backend := startMockOmniBackend(t)
	defer backend.Close()

	bridge := &omniBridge{
		servedModel: "MiniCPM-o-5_5",
		backendAddr: strings.TrimPrefix(backend.URL, "http://"),
	}
	srv := httptest.NewServer(bridge.routes())
	defer srv.Close()

	// Loading before prewarm
	resp, err := http.Get(srv.URL + "/health")
	if err != nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("pre-ready /health status=%v err=%v want 503", resp.StatusCode, err)
	}
	resp.Body.Close()

	if _, err := bridge.waitAndPrewarm(context.Background(), true, "metal"); err != nil {
		t.Fatalf("waitAndPrewarm: %v", err)
	}
	bridge.ready.Store(true)

	resp, err = http.Get(srv.URL + "/health")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("ready /health status=%v err=%v want 200", resp.StatusCode, err)
	}
	resp.Body.Close()

	// /v1/models
	resp, err = http.Get(srv.URL + "/v1/models")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("/v1/models err=%v", err)
	}
	var modelsBody map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&modelsBody)
	resp.Body.Close()
	if modelsBody["data"].([]any)[0].(map[string]any)["id"] != "MiniCPM-o-5_5" {
		t.Fatalf("unexpected models response: %v", modelsBody)
	}

	// /v1/chat/completions (non-streaming + streaming)
	chatReq := `{"model":"any","messages":[{"role":"user","content":"hello"}],"stream":false}`
	resp, err = http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(chatReq))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("chat non-stream err=%v status=%v", err, resp.StatusCode)
	}
	var chatResp map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&chatResp)
	resp.Body.Close()
	gotTxt := chatResp["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)["content"]
	if gotTxt != "Hello Mac!" {
		t.Fatalf("chat content=%q want 'Hello Mac!'", gotTxt)
	}

	// /v1/chat/completions (streaming SSE)
	streamReq := `{"model":"any","messages":[{"role":"user","content":"hello"}],"stream":true}`
	resp, err = http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(streamReq))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("chat stream err=%v status=%v", err, resp.StatusCode)
	}
	var sseBuf bytes.Buffer
	_, _ = sseBuf.ReadFrom(resp.Body)
	resp.Body.Close()
	sseText := sseBuf.String()
	if !strings.Contains(sseText, `"content":"Hello "`) || !strings.Contains(sseText, `"content":"Mac!"`) || !strings.Contains(sseText, "data: [DONE]") {
		t.Fatalf("unexpected SSE stream: %s", sseText)
	}

	// /v1/realtime end-to-end + barge-in cancel
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/realtime"
	c, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial /v1/realtime: %v", err)
	}
	defer c.CloseNow()

	var ev map[string]any
	if err := wsjson.Read(ctx, c, &ev); err != nil || ev["type"] != "session.created" {
		t.Fatalf("expected session.created, got %v err=%v", ev, err)
	}
	// Empty session.update (as sent by GPUWorks RealtimePage.tsx)
	_ = wsjson.Write(ctx, c, map[string]any{"type": "session.update", "model": "MiniCPM-o-5_5", "session": map[string]any{}})
	if err := wsjson.Read(ctx, c, &ev); err != nil || ev["type"] != "session.updated" {
		t.Fatalf("expected session.updated, got %v err=%v", ev, err)
	}
	// Send 1 second of 24 kHz PCM16 audio + commit + response.create (as Playground does)
	pcm := make([]byte, 24000*2)
	_ = wsjson.Write(ctx, c, map[string]any{"type": "input_audio_buffer.append", "audio": base64.StdEncoding.EncodeToString(pcm)})
	_ = wsjson.Write(ctx, c, map[string]any{"type": "input_audio_buffer.commit"})
	_ = wsjson.Write(ctx, c, map[string]any{"type": "response.create"})

	seen := map[string]bool{}
	for !seen["response.done"] {
		if err := wsjson.Read(ctx, c, &ev); err != nil {
			t.Fatalf("read realtime event: %v (seen=%v)", err, seen)
		}
		et, _ := ev["type"].(string)
		seen[et] = true
	}
	for _, want := range []string{"input_audio_buffer.committed", "response.created", "response.audio_transcript.delta", "response.audio.delta", "response.audio.done", "response.done"} {
		if !seen[want] {
			t.Fatalf("missing realtime event %q (seen=%v)", want, seen)
		}
	}

	// Verify canceled HTTP chat request does not hang while realtime holds sessionSem
	reqCtx, reqCancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer reqCancel()
	httpReq, _ := http.NewRequestWithContext(reqCtx, http.MethodPost, srv.URL+"/v1/chat/completions", strings.NewReader(chatReq))
	httpReq.Header.Set("Content-Type", "application/json")
	if resp2, err2 := http.DefaultClient.Do(httpReq); err2 == nil {
		resp2.Body.Close()
		if resp2.StatusCode == http.StatusOK {
			t.Fatalf("expected chat while realtime active to abort/timeout, got 200")
		}
	}

	// Mid-session session.update (changing instructions + modalities) + response.cancel under -race
	_ = wsjson.Write(ctx, c, map[string]any{
		"type": "session.update",
		"session": map[string]any{
			"instructions": "Be concise",
			"modalities":   []string{"text"},
		},
	})
	for {
		if err := wsjson.Read(ctx, c, &ev); err != nil {
			t.Fatalf("read session.updated: %v", err)
		}
		if ev["type"] == "session.updated" {
			sess := ev["session"].(map[string]any)
			mods := sess["modalities"].([]any)
			if len(mods) != 1 || mods[0] != "text" {
				t.Fatalf("expected text-only modalities after update, got %v", mods)
			}
			break
		}
	}
	_ = wsjson.Write(ctx, c, map[string]any{"type": "response.cancel"})
	for {
		if err := wsjson.Read(ctx, c, &ev); err != nil {
			t.Fatalf("read response.cancelled: %v", err)
		}
		if ev["type"] == "response.cancelled" {
			break
		}
	}
}

func TestToolCallsParsingAndHistoryNormalization(t *testing.T) {
	// Standard JSON <tool_call>
	clean, calls := parseToolCalls("Let me click that.\n<tool_call>\n{\"name\": \"mouse_click\", \"arguments\": {\"x\": 500, \"y\": 320}}\n</tool_call>")
	if clean != "Let me click that." || len(calls) != 1 || calls[0].Function.Name != "mouse_click" || calls[0].Function.Arguments != `{"x": 500, "y": 320}` {
		t.Fatalf("unexpected JSON tool parse: clean=%q calls=%+v", clean, calls)
	}

	// Qwen3-coder XML <function=...> form
	clean2, calls2 := parseToolCalls("<tool_call>\n<function=type_text>\n<parameter=text>hello</parameter>\n<parameter=enter>true</parameter>\n</function>\n</tool_call>")
	if clean2 != "" || len(calls2) != 1 || calls2[0].Function.Name != "type_text" || !strings.Contains(calls2[0].Function.Arguments, `"text":"hello"`) || !strings.Contains(calls2[0].Function.Arguments, `"enter":true`) {
		t.Fatalf("unexpected XML tool parse: clean=%q calls=%+v", clean2, calls2)
	}

	// Multi-turn history normalization (assistant tool_calls + role=tool)
	raw := []json.RawMessage{
		json.RawMessage(`{"role":"user","content":"click OK"}`),
		json.RawMessage(`{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"click","arguments":"{\"x\":10}"}}]}`),
		json.RawMessage(`{"role":"tool","tool_call_id":"call_1","name":"click","content":"ok"}`),
	}
	msgs, err := normalizeChatMessages(raw)
	if err != nil {
		t.Fatalf("normalizeChatMessages: %v", err)
	}
	if len(msgs) != 3 {
		t.Fatalf("len=%d want 3", len(msgs))
	}
	if !strings.Contains(msgs[1]["content"].(string), `<tool_call>`) {
		t.Fatalf("assistant tool_calls not serialized: %v", msgs[1])
	}
	if msgs[2]["role"] != "user" || !strings.Contains(msgs[2]["content"].(string), `<tool_response name="click">`) {
		t.Fatalf("tool role not normalized: %v", msgs[2])
	}
	injected := injectToolSystemPrompt(msgs, []json.RawMessage{json.RawMessage(`{"type":"function","function":{"name":"click"}}`)})
	if injected[0]["role"] != "system" || !strings.Contains(injected[0]["content"].(string), "<tools>") {
		t.Fatalf("system tools prompt not injected: %v", injected[0])
	}

	// Streaming tool_calls JSON must preserve required "index": 0
	idx0 := 0
	calls[0].Index = &idx0
	rawCallJSON, err := json.Marshal(calls[0])
	if err != nil || !strings.Contains(string(rawCallJSON), `"index":0`) {
		t.Fatalf("streaming tool_call missing required index:0: %s err=%v", string(rawCallJSON), err)
	}
}
