package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// Start admits one turn using the caller's durable task identity. The pinned
// API retains keyed admissions for 24 hours, not indefinitely; neither this
// client nor recovery automatically repeats a request after an uncertain result.
// session_id selects the workspace's Hermes-native API session, including the
// server's continuation-tip resolution after context compression.
func (c *Client) Start(ctx context.Context, gateway, token, traffic, session, taskID, input string) (Run, error) {
	if !identity.MatchString(session) || !identity.MatchString(taskID) || strings.TrimSpace(input) == "" || len(input) > MaxRequestBytes {
		return Run{}, errors.New("invalid Hermes session, task identity or input")
	}
	body, _ := json.Marshal(struct {
		Input     string `json:"input"`
		SessionID string `json:"session_id"`
	}{input, session})
	if len(body) > MaxRequestBytes {
		return Run{}, errors.New("Hermes request exceeds API byte limit")
	}
	headers := http.Header{"Idempotency-Key": []string{taskID}, "X-Hermes-Session-Key": []string{session}}
	response, err := c.request(ctx, gateway, token, traffic, "POST", "/v1/runs", body, headers, false)
	if err != nil {
		return Run{}, err
	}
	data, err := boundedBody(response, MaxRunJSONBytes)
	if err != nil {
		return Run{}, err
	}
	return decodeRun(data, "")
}
func decodeRun(data []byte, expected string) (Run, error) {
	var run Run
	if json.Unmarshal(data, &run) != nil || !identity.MatchString(run.RunID) || run.Status == "" || (expected != "" && run.RunID != expected) || (run.Object != "" && run.Object != "hermes.run") {
		return Run{}, errors.New("invalid Hermes run status or identity mismatch")
	}
	return run, nil
}
func (c *Client) Status(ctx context.Context, gateway, token, traffic, runID string) (Run, error) {
	if !identity.MatchString(runID) {
		return Run{}, errors.New("invalid Hermes run identity")
	}
	response, err := c.request(ctx, gateway, token, traffic, "GET", "/v1/runs/"+runID, nil, nil, false)
	if err != nil {
		return Run{}, err
	}
	data, err := boundedBody(response, MaxRunJSONBytes)
	if err != nil {
		return Run{}, err
	}
	return decodeRun(data, runID)
}

// Stop acknowledges a control request. "stopping" is not cancellation proof;
// callers must subsequently observe Status or a matching terminal run event.
func (c *Client) Stop(ctx context.Context, gateway, token, traffic, runID string) (Run, error) {
	if !identity.MatchString(runID) {
		return Run{}, errors.New("invalid Hermes run identity")
	}
	response, err := c.request(ctx, gateway, token, traffic, "POST", "/v1/runs/"+runID+"/stop", []byte("{}"), nil, false)
	if err != nil {
		return Run{}, err
	}
	data, err := boundedBody(response, MaxRunJSONBytes)
	if err != nil {
		return Run{}, err
	}
	return decodeRun(data, runID)
}

// Events only attaches an observer. It does not start, continue or replay agent
// work; read failures leave outcome reconciliation to Status of this exact run.
func (c *Client) Events(ctx context.Context, gateway, token, traffic, runID string) (*http.Response, error) {
	if !identity.MatchString(runID) {
		return nil, errors.New("invalid Hermes run identity")
	}
	response, err := c.request(ctx, gateway, token, traffic, "GET", "/v1/runs/"+runID+"/events", nil, nil, true)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != 200 {
		response.Body.Close()
		return nil, &HTTPError{StatusCode: response.StatusCode}
	}
	if !strings.HasPrefix(strings.ToLower(response.Header.Get("Content-Type")), "text/event-stream") {
		response.Body.Close()
		return nil, errors.New("Hermes events endpoint did not return SSE")
	}
	return response, nil
}

func (c *Client) Capabilities(ctx context.Context, gateway, token, traffic string) (Capabilities, error) {
	response, err := c.request(ctx, gateway, token, traffic, "GET", "/v1/capabilities", nil, nil, false)
	if err != nil {
		return Capabilities{}, err
	}
	data, err := boundedBody(response, 1<<20)
	if err != nil {
		return Capabilities{}, err
	}
	var caps Capabilities
	if json.Unmarshal(data, &caps) != nil || caps.Object != "hermes.api_server.capabilities" || caps.Platform != "hermes-agent" || caps.Features == nil {
		return caps, errors.New("invalid Hermes capabilities")
	}
	return caps, nil
}
func (c Capabilities) Supports(feature string) bool {
	var enabled bool
	return json.Unmarshal(c.Features[feature], &enabled) == nil && enabled
}
