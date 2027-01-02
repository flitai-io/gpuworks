package main

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

//go:embed default_ref_audio.wav
var embeddedDefaultRefAudioWAV []byte

var (
	defaultRefAudioOnce sync.Once
	defaultRefAudioB64  string
)

func getDefaultRefAudioB64() string {
	defaultRefAudioOnce.Do(func() {
		if len(embeddedDefaultRefAudioWAV) > 0 {
			defaultRefAudioB64 = base64.StdEncoding.EncodeToString(embeddedDefaultRefAudioWAV)
		}
	})
	return defaultRefAudioB64
}

// isSemanticV5Request detects MiniCPM-o 5.5 native semantic-v5 WebSocket clients
// such as OpenBMB/CPM-o-Desktop, LivePilot, and OpenBMB/MiniCPM-o-Demo, while
// leaving plain /v1/realtime requests (e.g. GPUWorks Realtime Playground) on the
// OpenAI Realtime GA handler.
func isSemanticV5Request(r *http.Request) bool {
	q := r.URL.Query()
	for _, key := range []string{"mode", "source_mode"} {
		switch strings.ToLower(strings.TrimSpace(q.Get(key))) {
		case "audio", "omni", "video":
			return true
		}
	}
	for _, key := range []string{"protocol", "dialect"} {
		switch strings.ToLower(strings.TrimSpace(q.Get(key))) {
		case "semantic-v5", "v5":
			return true
		}
	}
	if strings.TrimSpace(q.Get("ref_audio_lang")) != "" {
		return true
	}
	for _, hdr := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, proto := range strings.Split(hdr, ",") {
			if strings.EqualFold(strings.TrimSpace(proto), "map.realtime") {
				return true
			}
		}
	}
	return false
}

func semanticV5ModeFromRequest(r *http.Request) string {
	q := r.URL.Query()
	mode := strings.ToLower(strings.TrimSpace(q.Get("mode")))
	if mode == "" {
		mode = strings.ToLower(strings.TrimSpace(q.Get("source_mode")))
	}
	switch mode {
	case "omni", "video":
		return "omni"
	default:
		return "audio"
	}
}

func clientOffersSubprotocol(r *http.Request, want string) bool {
	for _, hdr := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, proto := range strings.Split(hdr, ",") {
			if strings.EqualFold(strings.TrimSpace(proto), want) {
				return true
			}
		}
	}
	return false
}

// prepareSemanticV5Init normalizes a semantic-v5 session.init frame before
// forwarding it to llama-omni-server's /backend WebSocket, mirroring
// CPM-o-Desktop's local gateway contract.
func prepareSemanticV5Init(raw []byte, queryMode, refAudioB64 string) ([]byte, error) {
	var msg map[string]any
	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil, fmt.Errorf("invalid session.init JSON: %w", err)
	}
	if typ, _ := msg["type"].(string); typ != "session.init" {
		return nil, fmt.Errorf("expected session.init, got %q", typ)
	}
	payload, ok := msg["payload"].(map[string]any)
	if !ok || payload == nil {
		return nil, fmt.Errorf("session.init payload must be an object")
	}

	delete(payload, "session_id")
	if mode, _ := payload["mode"].(string); strings.TrimSpace(mode) == "" {
		payload["mode"] = "full_duplex"
	}
	if inMode, _ := payload["input_mode"].(string); strings.TrimSpace(inMode) == "" {
		if queryMode == "omni" || queryMode == "video" {
			payload["input_mode"] = "omni"
		} else {
			payload["input_mode"] = "audio"
		}
	}

	if fc, _ := payload["fc_duplex"].(bool); fc {
		cfg, _ := payload["config"].(map[string]any)
		if cfg == nil {
			cfg = map[string]any{}
			payload["config"] = cfg
		}
		if up, hasUP := payload["unit_policy"]; hasUP && cfg["unit_policy"] == nil {
			cfg["unit_policy"] = up
		}

		sys, _ := payload["system"].(map[string]any)
		if sys == nil {
			sys = map[string]any{}
			payload["system"] = sys
		}
		segs, _ := sys["segments"].([]any)
		var existingAudio any
		for _, item := range segs {
			seg, _ := item.(map[string]any)
			if seg != nil && seg["kind"] == "audio" && seg["audio"] != nil {
				existingAudio = seg["audio"]
				break
			}
		}

		if payload["tts_prompt_audio"] == nil {
			if existingAudio != nil {
				payload["tts_prompt_audio"] = existingAudio
			} else if refAudioB64 != "" {
				payload["tts_prompt_audio"] = map[string]any{
					"source": "base64",
					"format": "wav",
					"data":   refAudioB64,
				}
			}
		}

		if existingAudio == nil && payload["tts_prompt_audio"] != nil {
			segs = append(segs,
				map[string]any{"kind": "text", "text": "请模仿以下音色回答："},
				map[string]any{"kind": "audio", "audio": payload["tts_prompt_audio"]},
			)
			sys["segments"] = segs
		}
	}

	return json.Marshal(msg)
}

// rewriteSemanticV5Upstream adapts top-level semantic-v5 client frames for
// llama-omni-server /backend. Non-control frames (such as input.append with
// large audio/video base64 payloads) are returned verbatim without re-encoding.
func rewriteSemanticV5Upstream(raw []byte) (out []byte, isClose bool) {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return raw, false
	}
	if head.Type == "session.close" {
		return nil, true
	}
	switch head.Type {
	case "input.tool_result", "input.tool_result.delta", "input.tool_result.done", "input.standalone_event":
		var msg map[string]any
		if err := json.Unmarshal(raw, &msg); err != nil {
			return raw, false
		}
		msg["type"] = strings.TrimPrefix(head.Type, "input.")
		encoded, err := json.Marshal(msg)
		if err != nil {
			return raw, false
		}
		return encoded, false
	default:
		return raw, false
	}
}

func (b *omniBridge) handleInfo(w http.ResponseWriter, _ *http.Request) {
	if !b.isReady() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "loading"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"models": []map[string]any{{
			"id":                b.servedModel,
			"object":            "model",
			"llm_context_limit": 16384,
			"capabilities": map[string]any{
				"request_types": []string{"audio_duplex", "omni_duplex", "omni_fc"},
				"modes":         []string{"audio", "omni"},
			},
		}},
	})
}

func (b *omniBridge) handleSemanticV5(w http.ResponseWriter, r *http.Request) {
	if !b.isReady() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": map[string]any{"message": "backend still loading", "type": "server_error"},
		})
		return
	}

	acceptOpts := &websocket.AcceptOptions{InsecureSkipVerify: true}
	if clientOffersSubprotocol(r, "map.realtime") {
		acceptOpts.Subprotocols = []string{"map.realtime"}
	}
	client, err := websocket.Accept(w, r, acceptOpts)
	if err != nil {
		log.Printf("semantic-v5 accept error: %v", err)
		return
	}
	client.SetReadLimit(32 * 1024 * 1024)
	defer func() { _ = client.CloseNow() }()

	if !b.tryAcquireSession() {
		_ = wsjson.Write(r.Context(), client, map[string]any{
			"type":   "session.closed",
			"reason": "local_model_busy",
		})
		_ = client.Close(websocket.StatusTryAgainLater, "local_model_busy")
		return
	}
	defer b.releaseSession()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	backend, resp, err := websocket.Dial(dialCtx, b.backendWSURL(), nil)
	dialCancel()
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		log.Printf("semantic-v5 dial backend error: %v", err)
		_ = wsjson.Write(ctx, client, map[string]any{
			"type":    "session.closed",
			"reason":  "engine_offline",
			"message": err.Error(),
		})
		_ = client.Close(websocket.StatusInternalError, "engine offline")
		return
	}
	backend.SetReadLimit(64 * 1024 * 1024)
	defer func() { _ = backend.CloseNow() }()

	var clientSendMu sync.Mutex
	sendClientRaw := func(msgType websocket.MessageType, data []byte) error {
		clientSendMu.Lock()
		defer clientSendMu.Unlock()
		return client.Write(ctx, msgType, data)
	}
	sendClientJSON := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return sendClientRaw(websocket.MessageText, data)
	}

	if err := sendClientJSON(map[string]any{"type": "session.queue_done"}); err != nil {
		return
	}

	backendDone := make(chan struct{})
	go func() {
		defer close(backendDone)
		defer cancel()
		for {
			msgType, data, err := backend.Read(ctx)
			if err != nil {
				return
			}
			if err := sendClientRaw(msgType, data); err != nil {
				return
			}
		}
	}()

	queryMode := semanticV5ModeFromRequest(r)
	initCtx, initCancel := context.WithTimeout(ctx, 30*time.Second)
	_, firstRaw, err := client.Read(initCtx)
	initCancel()
	if err != nil {
		_ = backend.CloseNow()
		<-backendDone
		return
	}
	initFrame, err := prepareSemanticV5Init(firstRaw, queryMode, getDefaultRefAudioB64())
	if err != nil {
		_ = sendClientJSON(map[string]any{
			"type":    "session.closed",
			"reason":  "invalid_init",
			"message": err.Error(),
		})
		_ = client.Close(websocket.StatusPolicyViolation, "invalid session.init")
		_ = backend.CloseNow()
		<-backendDone
		return
	}
	if err := backend.Write(ctx, websocket.MessageText, initFrame); err != nil {
		_ = backend.CloseNow()
		<-backendDone
		return
	}

	for {
		msgType, raw, err := client.Read(ctx)
		if err != nil {
			break
		}
		if msgType != websocket.MessageText {
			if err := backend.Write(ctx, msgType, raw); err != nil {
				break
			}
			continue
		}
		out, isClose := rewriteSemanticV5Upstream(raw)
		if isClose {
			_ = sendClientJSON(map[string]any{
				"type":   "session.closed",
				"reason": "client_disconnected",
			})
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = backend.Write(closeCtx, websocket.MessageText, []byte(`{"type":"session.close"}`))
			closeCancel()
			_ = client.Close(websocket.StatusNormalClosure, "client_disconnected")
			break
		}
		if err := backend.Write(ctx, websocket.MessageText, out); err != nil {
			break
		}
	}

	cancel()
	_ = backend.CloseNow()
	<-backendDone
}
