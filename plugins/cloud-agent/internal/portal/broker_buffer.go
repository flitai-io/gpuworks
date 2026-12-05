package portal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"gpuworks.ai/cloud-agent/internal/openclaw"
)

const MaxBufferedCompletionBytes = 8 << 20

type completionFunction struct {
	Name      string  `json:"name"`
	Arguments *string `json:"arguments"`
}
type completionTool struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function completionFunction `json:"function"`
}
type completionMessage struct {
	Role             string           `json:"role"`
	Content          json.RawMessage  `json:"content,omitempty"`
	Reasoning        json.RawMessage  `json:"reasoning,omitempty"`
	ReasoningContent json.RawMessage  `json:"reasoning_content,omitempty"`
	Refusal          json.RawMessage  `json:"refusal,omitempty"`
	ToolCalls        []completionTool `json:"tool_calls,omitempty"`
}
type completionChoice struct {
	Index        *int               `json:"index"`
	Message      *completionMessage `json:"message"`
	FinishReason *string            `json:"finish_reason"`
	Logprobs     json.RawMessage    `json:"logprobs,omitempty"`
}
type fullCompletion struct {
	ID                string                  `json:"id"`
	Object            string                  `json:"object"`
	Created           int64                   `json:"created"`
	Model             string                  `json:"model"`
	SystemFingerprint json.RawMessage         `json:"system_fingerprint,omitempty"`
	ServiceTier       json.RawMessage         `json:"service_tier,omitempty"`
	Choices           []completionChoice      `json:"choices"`
	Usage             json.RawMessage         `json:"usage,omitempty"`
	Error             *openclaw.ResponseError `json:"error,omitempty"`
}
type bufferedTool struct {
	Index int `json:"index"`
	completionTool
}
type bufferedDelta struct {
	Role             string          `json:"role,omitempty"`
	Content          json.RawMessage `json:"content,omitempty"`
	Reasoning        json.RawMessage `json:"reasoning,omitempty"`
	ReasoningContent json.RawMessage `json:"reasoning_content,omitempty"`
	Refusal          json.RawMessage `json:"refusal,omitempty"`
	ToolCalls        []bufferedTool  `json:"tool_calls,omitempty"`
}
type bufferedChoice struct {
	Index        int             `json:"index"`
	Delta        bufferedDelta   `json:"delta"`
	FinishReason *string         `json:"finish_reason"`
	Logprobs     json.RawMessage `json:"logprobs,omitempty"`
}
type bufferedChunk struct {
	ID                string           `json:"id"`
	Object            string           `json:"object"`
	Created           int64            `json:"created"`
	Model             string           `json:"model"`
	SystemFingerprint json.RawMessage  `json:"system_fingerprint,omitempty"`
	ServiceTier       json.RawMessage  `json:"service_tier,omitempty"`
	Choices           []bufferedChoice `json:"choices"`
	Usage             json.RawMessage  `json:"usage,omitempty"`
}

func toolBufferRequest(request map[string]json.RawMessage, enabled bool) (bool, bool, error) {
	if !enabled {
		return false, false, nil
	}
	var stream bool
	if raw := request["stream"]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &stream); err != nil {
			return false, false, errors.New("stream must be a boolean")
		}
	}
	if !stream {
		return false, false, nil
	}
	var tools []json.RawMessage
	if raw := request["tools"]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &tools); err != nil {
			return false, false, errors.New("tools must be an array")
		}
	}
	if len(tools) == 0 {
		return false, false, nil
	}
	var options struct {
		IncludeUsage bool `json:"include_usage"`
	}
	if raw := request["stream_options"]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &options); err != nil {
			return false, false, errors.New("invalid stream options")
		}
	}
	request["stream"] = json.RawMessage("false")
	delete(request, "stream_options")
	return true, options.IncludeUsage, nil
}

// completeChunks preserves the completed payload as one delta, then reports
// its actual finish reason separately. It does not invent token boundaries or
// timing. All validation and serialization happen before any SSE headers.
func completeChunks(body []byte, includeUsage bool) ([][]byte, error) {
	var response fullCompletion
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, errors.New("upstream completion is not valid JSON")
	}
	if response.Error != nil {
		return nil, errors.New(openclaw.ErrorSummary(response.Error, "upstream completion failed"))
	}
	if response.ID == "" || response.Model == "" || response.Created <= 0 || response.Object != "chat.completion" || len(response.Choices) == 0 {
		return nil, errors.New("upstream completion is missing required metadata or choices")
	}
	payload := bufferedChunk{ID: response.ID, Object: "chat.completion.chunk", Created: response.Created, Model: response.Model, SystemFingerprint: response.SystemFingerprint, ServiceTier: response.ServiceTier, Choices: []bufferedChoice{}}
	finished := payload
	finished.Choices = []bufferedChoice{}
	indices := map[int]bool{}
	for _, choice := range response.Choices {
		if choice.Index == nil || indices[*choice.Index] || *choice.Index < 0 || choice.Message == nil || choice.Message.Role != "assistant" || choice.FinishReason == nil || *choice.FinishReason == "" {
			return nil, errors.New("upstream completion has a malformed choice")
		}
		indices[*choice.Index] = true
		message := choice.Message
		delta := bufferedDelta{Role: message.Role, Content: message.Content, Reasoning: message.Reasoning, ReasoningContent: message.ReasoningContent, Refusal: message.Refusal}
		for index, tool := range message.ToolCalls {
			if tool.ID == "" || tool.Type != "function" || tool.Function.Name == "" || tool.Function.Arguments == nil {
				return nil, errors.New("upstream completion has a malformed tool call")
			}
			delta.ToolCalls = append(delta.ToolCalls, bufferedTool{Index: index, completionTool: tool})
		}
		payload.Choices = append(payload.Choices, bufferedChoice{Index: *choice.Index, Delta: delta, Logprobs: choice.Logprobs})
		finished.Choices = append(finished.Choices, bufferedChoice{Index: *choice.Index, Delta: bufferedDelta{}, FinishReason: choice.FinishReason})
	}
	first, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	last, err := json.Marshal(finished)
	if err != nil {
		return nil, err
	}
	chunks := [][]byte{first, last}
	if includeUsage {
		if len(response.Usage) == 0 || string(response.Usage) == "null" || !strings.HasPrefix(strings.TrimSpace(string(response.Usage)), "{") {
			return nil, errors.New("upstream completion omitted requested usage")
		}
		usage := payload
		usage.Choices = []bufferedChoice{}
		usage.Usage = response.Usage
		encoded, err := json.Marshal(usage)
		if err != nil {
			return nil, err
		}
		chunks = append(chunks, encoded)
	}
	return chunks, nil
}

func bufferedToolResponse(w http.ResponseWriter, response *http.Response, includeUsage bool) {
	body, err := io.ReadAll(io.LimitReader(response.Body, MaxBufferedCompletionBytes+1))
	if err != nil || len(body) > MaxBufferedCompletionBytes {
		fail(w, 502, errors.New("buffered upstream completion exceeded its read budget"))
		return
	}
	if response.StatusCode != http.StatusOK {
		w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
		if retry := response.Header.Get("Retry-After"); retry != "" {
			w.Header().Set("Retry-After", retry)
		}
		w.WriteHeader(response.StatusCode)
		_, _ = w.Write(body)
		return
	}
	chunks, err := completeChunks(body, includeUsage)
	if err != nil {
		fail(w, 502, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	for _, chunk := range chunks {
		if _, err = fmt.Fprintf(w, "data: %s\n\n", chunk); err != nil {
			return
		}
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}
