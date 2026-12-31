package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	maxChatBodyBytes    = 64 << 20
	chatBackendReadIdle = 2 * time.Minute
)

type chatCompletionReq struct {
	Model               string            `json:"model"`
	Messages            []json.RawMessage `json:"messages"`
	Tools               []json.RawMessage `json:"tools"`
	ToolChoice          any               `json:"tool_choice"`
	Stream              bool              `json:"stream"`
	MaxTokens           int               `json:"max_tokens"`
	MaxCompletionTokens int               `json:"max_completion_tokens"`
}

type openAIToolCall struct {
	Index    *int               `json:"index,omitempty"`
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function openAIFunctionCall `json:"function"`
}

type openAIFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

func readBackendEvent(ctx context.Context, bc *websocket.Conn, idle time.Duration, out *map[string]any) error {
	rctx, cancel := context.WithTimeout(ctx, idle)
	defer cancel()
	return wsjson.Read(rctx, bc, out)
}

func (b *omniBridge) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"message": "method not allowed"}})
		return
	}
	if !b.isReady() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]any{"message": "backend still loading"}})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxChatBodyBytes)
	var req chatCompletionReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "invalid JSON: " + err.Error()}})
		return
	}
	if len(req.Messages) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "messages must not be empty"}})
		return
	}
	maxNew := req.MaxCompletionTokens
	if maxNew <= 0 {
		maxNew = req.MaxTokens
	}
	if maxNew <= 0 {
		maxNew = 512
	}

	converted, err := normalizeChatMessages(req.Messages)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": err.Error()}})
		return
	}
	hasTools := len(req.Tools) > 0 && req.ToolChoice != "none"
	if hasTools {
		converted = injectToolSystemPrompt(converted, req.Tools)
	}

	ctx := r.Context()
	// Serialize against active omni sessions since llama-omni-server holds one octx,
	// while still honoring HTTP client cancellation.
	if !b.acquireSession(ctx) {
		writeJSON(w, http.StatusRequestTimeout, map[string]any{"error": map[string]any{"message": "request canceled while waiting for omni session"}})
		return
	}
	defer b.releaseSession()

	dialCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	bc, resp, err := websocket.Dial(dialCtx, b.backendWSURL(), nil)
	cancel()
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": "connect omni backend: " + err.Error()}})
		return
	}
	bc.SetReadLimit(64 * 1024 * 1024)
	defer func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = wsjson.Write(closeCtx, bc, map[string]any{"type": "session.close"})
		closeCancel()
		_ = bc.Close(websocket.StatusNormalClosure, "done")
	}()

	if err := wsjson.Write(ctx, bc, map[string]any{
		"type": "session.init",
		"payload": map[string]any{
			"mode":    "turn_based",
			"use_tts": false,
		},
	}); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": err.Error()}})
		return
	}
	var created map[string]any
	if err := readBackendEvent(ctx, bc, 30*time.Second, &created); err != nil || created["type"] != "session.created" {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": "backend session.init failed"}})
		return
	}

	if err := wsjson.Write(ctx, bc, map[string]any{
		"type": "input.append",
		"input": map[string]any{
			"messages":        converted,
			"streaming":       true,
			"enable_thinking": false,
			"generation": map[string]any{
				"max_new_tokens": maxNew,
			},
		},
	}); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": err.Error()}})
		return
	}

	chatID := newID("chatcmpl")
	now := time.Now().Unix()
	modelName := b.servedModel

	// When no tools are requested, stream deltas directly for minimum TTFT.
	if req.Stream && !hasTools {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		flusher, _ := w.(http.Flusher)

		sentRole := false
		for {
			var ev map[string]any
			if err := readBackendEvent(ctx, bc, chatBackendReadIdle, &ev); err != nil {
				return
			}
			switch ev["type"] {
			case "response.output.delta":
				if ev["kind"] != "text" {
					continue
				}
				txt, _ := ev["text"].(string)
				if txt == "" {
					continue
				}
				delta := map[string]any{"content": txt}
				if !sentRole {
					delta["role"] = "assistant"
					sentRole = true
				}
				writeSSE(w, map[string]any{
					"id":      chatID,
					"object":  "chat.completion.chunk",
					"created": now,
					"model":   modelName,
					"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": nil}},
				})
				if flusher != nil {
					flusher.Flush()
				}
			case "response.done":
				if !sentRole {
					if txt, _ := ev["text"].(string); txt != "" {
						writeSSE(w, map[string]any{
							"id":      chatID,
							"object":  "chat.completion.chunk",
							"created": now,
							"model":   modelName,
							"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": txt}, "finish_reason": nil}},
						})
					}
				}
				writeSSE(w, map[string]any{
					"id":      chatID,
					"object":  "chat.completion.chunk",
					"created": now,
					"model":   modelName,
					"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
				})
				_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
				if flusher != nil {
					flusher.Flush()
				}
				return
			case "session.closed":
				// Backend closed before response.done; abort stream without a fake [DONE].
				return
			}
		}
	}

	var full strings.Builder
	var metrics map[string]any
	for {
		var ev map[string]any
		if err := readBackendEvent(ctx, bc, chatBackendReadIdle, &ev); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": err.Error()}})
			return
		}
		switch ev["type"] {
		case "response.output.delta":
			if ev["kind"] == "text" {
				if txt, _ := ev["text"].(string); txt != "" {
					full.WriteString(txt)
				}
			}
		case "response.done":
			if full.Len() == 0 {
				if txt, _ := ev["text"].(string); txt != "" {
					full.WriteString(txt)
				}
			}
			if m, ok := ev["metrics"].(map[string]any); ok {
				metrics = m
			}
			text := full.String()
			var toolCalls []openAIToolCall
			if hasTools {
				text, toolCalls = parseToolCalls(text)
			}
			finishReason := "stop"
			if len(toolCalls) > 0 {
				finishReason = "tool_calls"
			}

			if req.Stream {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Cache-Control", "no-cache")
				w.Header().Set("Connection", "keep-alive")
				flusher, _ := w.(http.Flusher)

				delta := map[string]any{"role": "assistant"}
				if text != "" {
					delta["content"] = text
				}
				if len(toolCalls) > 0 {
					indexed := make([]openAIToolCall, len(toolCalls))
					for i, tc := range toolCalls {
						idx := i
						tc.Index = &idx
						indexed[i] = tc
					}
					delta["tool_calls"] = indexed
				}
				writeSSE(w, map[string]any{
					"id":      chatID,
					"object":  "chat.completion.chunk",
					"created": now,
					"model":   modelName,
					"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": nil}},
				})
				writeSSE(w, map[string]any{
					"id":      chatID,
					"object":  "chat.completion.chunk",
					"created": now,
					"model":   modelName,
					"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": finishReason}},
				})
				_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
				if flusher != nil {
					flusher.Flush()
				}
				return
			}

			msg := map[string]any{"role": "assistant"}
			if len(toolCalls) > 0 {
				if text != "" {
					msg["content"] = text
				} else {
					msg["content"] = nil
				}
				msg["tool_calls"] = toolCalls
			} else {
				msg["content"] = text
			}
			resp := map[string]any{
				"id":      chatID,
				"object":  "chat.completion",
				"created": now,
				"model":   modelName,
				"choices": []map[string]any{{
					"index":         0,
					"message":       msg,
					"finish_reason": finishReason,
				}},
			}
			if metrics != nil {
				if nt, ok := asInt(metrics["n_tokens"]); ok && nt > 0 {
					resp["usage"] = map[string]any{
						"prompt_tokens":     0,
						"completion_tokens": nt,
						"total_tokens":      nt,
					}
				}
			}
			writeJSON(w, http.StatusOK, resp)
			return
		case "session.closed":
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": "backend session closed before response.done"}})
			return
		}
	}
}

func injectToolSystemPrompt(msgs []map[string]any, tools []json.RawMessage) []map[string]any {
	var sb strings.Builder
	sb.WriteString("# Tools\n\nYou may call one or more functions to assist with the user query.\n\n")
	sb.WriteString("You are provided with function signatures within <tools></tools> XML tags:\n<tools>\n")
	for _, raw := range tools {
		sb.Write(raw)
		sb.WriteByte('\n')
	}
	sb.WriteString("</tools>\n\n")
	sb.WriteString("For each function call, return a json object with function name and arguments within <tool_call></tool_call> XML tags:\n")
	sb.WriteString("<tool_call>\n{\"name\": <function-name>, \"arguments\": <args-json-object>}\n</tool_call>")
	toolBlock := sb.String()

	if len(msgs) > 0 && (msgs[0]["role"] == "system" || msgs[0]["role"] == "developer") {
		existing := strings.TrimSpace(extractTextContent(msgs[0]["content"]))
		msgs[0]["role"] = "system"
		if existing != "" {
			msgs[0]["content"] = existing + "\n\n" + toolBlock
		} else {
			msgs[0]["content"] = toolBlock
		}
		return msgs
	}
	out := make([]map[string]any, 0, len(msgs)+1)
	out = append(out, map[string]any{"role": "system", "content": toolBlock})
	out = append(out, msgs...)
	return out
}

var (
	reToolCallBlock = regexp.MustCompile(`(?s)<tool_call>\s*(.*?)\s*</tool_call>`)
	reXMLFuncCall   = regexp.MustCompile(`(?s)<function=([^>\s]+)>\s*(.*?)\s*</function>`)
	reXMLParam      = regexp.MustCompile(`(?s)<parameter=([^>\s]+)>\s*(.*?)\s*</parameter>`)
)

func parseToolCalls(raw string) (string, []openAIToolCall) {
	matches := reToolCallBlock.FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		return raw, nil
	}
	calls := make([]openAIToolCall, 0, len(matches))
	for _, m := range matches {
		body := strings.TrimSpace(m[1])
		name, argsJSON, ok := parseSingleToolCall(body)
		if !ok {
			continue
		}
		calls = append(calls, openAIToolCall{
			ID:   newID("call"),
			Type: "function",
			Function: openAIFunctionCall{
				Name:      name,
				Arguments: argsJSON,
			},
		})
	}
	if len(calls) == 0 {
		return raw, nil
	}
	clean := strings.TrimSpace(reToolCallBlock.ReplaceAllString(raw, ""))
	return clean, calls
}

func parseSingleToolCall(body string) (string, string, bool) {
	// 1. Standard JSON form: {"name": "...", "arguments": {...}}
	var obj struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal([]byte(body), &obj); err == nil && obj.Name != "" {
		args := "{}"
		if len(obj.Arguments) > 0 {
			// If arguments was double-encoded as a JSON string, unwrap it.
			var asStr string
			if err := json.Unmarshal(obj.Arguments, &asStr); err == nil && strings.HasPrefix(strings.TrimSpace(asStr), "{") {
				args = strings.TrimSpace(asStr)
			} else {
				args = strings.TrimSpace(string(obj.Arguments))
			}
		}
		return obj.Name, args, true
	}

	// 2. Qwen3-coder XML form: <function=name><parameter=k>v</parameter></function>
	fm := reXMLFuncCall.FindStringSubmatch(body)
	if len(fm) == 3 {
		name := strings.TrimSpace(fm[1])
		params := map[string]any{}
		for _, pm := range reXMLParam.FindAllStringSubmatch(fm[2], -1) {
			k := strings.TrimSpace(pm[1])
			vRaw := strings.TrimSpace(pm[2])
			var v any
			if err := json.Unmarshal([]byte(vRaw), &v); err == nil {
				params[k] = v
			} else {
				params[k] = vRaw
			}
		}
		b, _ := json.Marshal(params)
		return name, string(b), true
	}
	return "", "", false
}

// normalizeChatMessages translates OpenAI content parts (including input_audio WAV,
// role=tool responses, and assistant tool_calls history) into llama-omni-server's
// turn_based message schema.
func normalizeChatMessages(rawMsgs []json.RawMessage) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(rawMsgs))
	for _, raw := range rawMsgs {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("invalid message: %w", err)
		}
		role, _ := m["role"].(string)
		if role == "tool" {
			text := extractTextContent(m["content"])
			if name, _ := m["name"].(string); name != "" {
				text = fmt.Sprintf("<tool_response name=%q>\n%s\n</tool_response>", name, text)
			} else {
				text = fmt.Sprintf("<tool_response>\n%s\n</tool_response>", text)
			}
			out = append(out, map[string]any{"role": "user", "content": text})
			continue
		}
		if role == "assistant" {
			if rawCalls, ok := m["tool_calls"].([]any); ok && len(rawCalls) > 0 {
				var sb strings.Builder
				if s := extractTextContent(m["content"]); s != "" {
					sb.WriteString(s)
					sb.WriteByte('\n')
				}
				for _, rc := range rawCalls {
					cm, _ := rc.(map[string]any)
					fn, _ := cm["function"].(map[string]any)
					if fn == nil {
						continue
					}
					name, _ := fn["name"].(string)
					argsStr := strings.TrimSpace(fmt.Sprintf("%v", fn["arguments"]))
					if fn["arguments"] == nil || argsStr == "" {
						argsStr = "{}"
					} else if !json.Valid([]byte(argsStr)) {
						quoted, _ := json.Marshal(argsStr)
						argsStr = string(quoted)
					}
					fmt.Fprintf(&sb, "<tool_call>\n{\"name\": %q, \"arguments\": %s}\n</tool_call>\n", name, argsStr)
				}
				out = append(out, map[string]any{"role": "assistant", "content": strings.TrimSpace(sb.String())})
				continue
			}
		}

		parts, ok := m["content"].([]any)
		if !ok {
			if m["content"] == nil {
				m["content"] = ""
			}
			out = append(out, m)
			continue
		}
		newParts := make([]any, 0, len(parts))
		for _, p := range parts {
			pm, ok := p.(map[string]any)
			if !ok {
				continue
			}
			if pm["type"] == "input_audio" {
				ia, _ := pm["input_audio"].(map[string]any)
				dataB64, _ := ia["data"].(string)
				rawAudio, err := base64.StdEncoding.DecodeString(stripDataURL(dataB64))
				if err != nil {
					return nil, fmt.Errorf("decode input_audio: %w", err)
				}
				f32, err := wavToFloat32Mono16k(rawAudio)
				if err != nil {
					return nil, err
				}
				newParts = append(newParts, map[string]any{
					"type": "audio",
					"data": float32ToBase64(f32),
				})
				continue
			}
			newParts = append(newParts, pm)
		}
		m["content"] = newParts
		out = append(out, m)
	}
	return out, nil
}

func extractTextContent(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, item := range c {
			if m, ok := item.(map[string]any); ok {
				if t, ok := m["text"].(string); ok && t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func writeSSE(w http.ResponseWriter, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
}
