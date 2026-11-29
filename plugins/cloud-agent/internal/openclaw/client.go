// Package openclaw uses the upstream versioned HTTP OpenResponses interface.
package openclaw

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct{ HTTP *http.Client }
type Request struct {
	Model           string `json:"model"`
	Input           string `json:"input"`
	Stream          bool   `json:"stream"`
	User            string `json:"user"`
	MaxOutputTokens int    `json:"max_output_tokens,omitempty"`
}

func (c *Client) Response(ctx context.Context, gateway, token, traffic, session, input string) (*http.Response, error) {
	return c.ResponseWithBudget(ctx, gateway, token, traffic, session, input, 0)
}

func (c *Client) ResponseWithBudget(ctx context.Context, gateway, token, traffic, session, input string, budget int) (*http.Response, error) {
	u, e := url.Parse(gateway)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("invalid internal Gateway HTTP endpoint")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/v1/responses"
	body, e := json.Marshal(Request{Model: "openclaw:main", Input: input, Stream: true, User: session, MaxOutputTokens: budget})
	if e != nil {
		return nil, e
	}
	req, e := http.NewRequestWithContext(ctx, "POST", u.String(), bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("X-OpenClaw-Session-Key", "agent:main:"+session)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("e2b-traffic-access-token", traffic)
	req.Header.Set("cube-traffic-access-token", traffic)
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Minute}
	}
	resp, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	if resp.StatusCode != 200 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("Gateway returned %d: %s", resp.StatusCode, b)
	}
	return resp, nil
}
