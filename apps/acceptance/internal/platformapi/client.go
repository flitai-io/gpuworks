package platformapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Environment variables the platform gives a resident service that
// declares x-gpuworks.platform: [jobs]; both empty off the platform.
const (
	EnvURL   = "GPUWORKS_PLATFORM_URL"
	EnvToken = "GPUWORKS_PLATFORM_TOKEN"
	// OnBehalfOfHeader forwards the identity header of the account the app
	// acts for; the platform records that account as the run's creator.
	OnBehalfOfHeader = "X-GPUWorks-On-Behalf-Of"
)

// Error codes the app reacts to (the platform's stable codes).
const (
	CodeCardBusy         = "APP_JOB_CARD_BUSY"
	CodeCardsShort       = "APP_JOB_CARDS_SHORT"
	CodeRunsLimit        = "APP_PLATFORM_RUNS_LIMIT"
	CodeBusy             = "APP_PLATFORM_BUSY"
	CodeOnBehalfInvalid  = "APP_ON_BEHALF_OF_INVALID"
	CodeGroupNotFound    = "APP_JOB_GROUP_NOT_FOUND"
	CodeRunNotFound      = "APP_JOB_RUN_NOT_FOUND"
	CodeServiceUnavail   = "SERVICE_UNAVAILABLE"
	CodeTransportFailure = "TRANSPORT"
)

// Error is a refused or failed call: the HTTP status and the platform's
// {error, code, params} body. Status 0 is a transport failure.
type Error struct {
	Status     int
	Code       string
	Message    string
	Params     map[string]any
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	if e.Status == 0 {
		return "platform API unreachable: " + e.Message
	}
	return fmt.Sprintf("platform API %d %s: %s", e.Status, e.Code, e.Message)
}

// Busy reports whether the call was refused only because cards, the
// instance's run budget or the API's rate are taken for now: retrying
// later may succeed.
func (e *Error) Busy() bool {
	switch e.Code {
	case CodeCardBusy, CodeCardsShort, CodeRunsLimit, CodeBusy:
		return true
	}
	return e.Status == http.StatusTooManyRequests
}

// Transient reports whether the call failed for a reason that is not about
// the request: the API unreachable or answering 5xx.
func (e *Error) Transient() bool {
	return e.Status == 0 || e.Status >= 500
}

// AsError returns err as an *Error when it is one.
func AsError(err error) (*Error, bool) {
	var e *Error
	ok := errors.As(err, &e)
	return e, ok
}

// Client calls the platform API of one instance.
type Client struct {
	// URL is $GPUWORKS_PLATFORM_URL (…/platform, no trailing slash).
	URL   string
	Token string
	HTTP  *http.Client
}

// FromEnv builds the client from the environment; ok is false off the
// platform (no URL).
func FromEnv(lookup func(string) (string, bool)) (*Client, bool) {
	u, _ := lookup(EnvURL)
	t, _ := lookup(EnvToken)
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	if u == "" {
		return nil, false
	}
	return &Client{URL: u, Token: strings.TrimSpace(t)}, true
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// maxBody bounds a response read: a page of 200 runs with their results
// fits well within it.
const maxBody = 16 << 20

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, header http.Header, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	target := c.URL + "/v1/" + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return &Error{Code: CodeTransportFailure, Message: err.Error()}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return &Error{Status: resp.StatusCode, Code: CodeTransportFailure, Message: err.Error()}
	}
	if resp.StatusCode >= 300 {
		return decodeError(resp, raw)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("platform API %s %s: decode: %w", method, path, err)
	}
	return nil
}

func decodeError(resp *http.Response, raw []byte) *Error {
	var body struct {
		Error  string         `json:"error"`
		Code   string         `json:"code"`
		Params map[string]any `json:"params"`
	}
	e := &Error{Status: resp.StatusCode}
	if json.Unmarshal(raw, &body) == nil {
		e.Code, e.Message, e.Params = body.Code, body.Error, body.Params
	}
	if e.Message == "" {
		e.Message = strings.TrimSpace(string(raw))
		if len(e.Message) > 200 {
			e.Message = e.Message[:200]
		}
	}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
		e.RetryAfter = time.Duration(s) * time.Second
	}
	return e
}

// Nodes lists the nodes the instance's jobs can run on.
func (c *Client) Nodes(ctx context.Context) ([]Node, error) {
	var out struct {
		Items []Node `json:"items"`
	}
	err := c.do(ctx, http.MethodGet, "nodes", nil, nil, nil, &out)
	return out.Items, err
}

// StartRun starts a run; onBehalfOf, when not empty, is the identity
// header of the account the app acts for.
func (c *Client) StartRun(ctx context.Context, req CreateRun, onBehalfOf string) (Run, error) {
	var h http.Header
	if onBehalfOf != "" {
		h = http.Header{OnBehalfOfHeader: {onBehalfOf}}
	}
	var out Run
	err := c.do(ctx, http.MethodPost, "job-runs", nil, req, h, &out)
	return out, err
}

// PageSize is the most runs one listing call returns.
const PageSize = 200

// GroupRuns lists every run of group, newest first, a page at a time
// (at most maxPages pages; the platform caps a page at PageSize).
func (c *Client) GroupRuns(ctx context.Context, group string, maxPages int) ([]Run, error) {
	var all []Run
	before := ""
	for page := 0; page < maxPages; page++ {
		q := url.Values{"group": {group}, "limit": {strconv.Itoa(PageSize)}}
		if before != "" {
			q.Set("before", before)
		}
		var out struct {
			Items []Run `json:"items"`
		}
		if err := c.do(ctx, http.MethodGet, "job-runs", q, nil, nil, &out); err != nil {
			return nil, err
		}
		all = append(all, out.Items...)
		if len(out.Items) < PageSize {
			return all, nil
		}
		before = out.Items[len(out.Items)-1].ID
	}
	return all, nil
}

// GetRun reads one run with its result's checks.
func (c *Client) GetRun(ctx context.Context, id string) (Run, error) {
	var out Run
	err := c.do(ctx, http.MethodGet, "job-runs/"+url.PathEscape(id), nil, nil, nil, &out)
	return out, err
}

// Group summarizes a run group; a group with no run yet is an *Error with
// CodeGroupNotFound.
func (c *Client) Group(ctx context.Context, group string) (Group, error) {
	var out Group
	err := c.do(ctx, http.MethodGet, "job-run-groups/"+url.PathEscape(group), nil, nil, nil, &out)
	return out, err
}

// CancelGroup cancels every run of group that has not ended.
func (c *Client) CancelGroup(ctx context.Context, group string) (GroupCancel, error) {
	var out GroupCancel
	err := c.do(ctx, http.MethodPost, "job-run-groups/"+url.PathEscape(group)+"/cancel", nil, nil, nil, &out)
	return out, err
}

// LogTail returns the last tail lines (1-200) of a rank's container logs.
func (c *Client) LogTail(ctx context.Context, id string, rank, tail int) ([]string, error) {
	q := url.Values{"rank": {strconv.Itoa(rank)}, "tail": {strconv.Itoa(tail)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL+"/v1/job-runs/"+url.PathEscape(id)+"/logs?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.http().Do(req)
	if err != nil {
		return nil, &Error{Code: CodeTransportFailure, Message: err.Error()}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, decodeError(resp, raw)
	}
	text := strings.TrimRight(string(raw), "\n")
	if text == "" {
		return nil, nil
	}
	return strings.Split(text, "\n"), nil
}

// JobOptions reads the form dictionary of job.
func (c *Client) JobOptions(ctx context.Context, job string) (JobOptions, error) {
	var out JobOptions
	err := c.do(ctx, http.MethodGet, "job-options", url.Values{"job": {job}}, nil, nil, &out)
	return out, err
}
