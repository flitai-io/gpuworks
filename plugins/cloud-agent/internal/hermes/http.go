package hermes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const MaxRunJSONBytes = 16 << 20
const MaxHistoryJSONBytes = 8 << 20

var ErrNotFound = errors.New("Hermes record not found; execution outcome is unknown")
var ErrResponseLimit = errors.New("Hermes response exceeds bounded read limit")

type HTTPError struct{ StatusCode int }

func (e *HTTPError) Error() string { return fmt.Sprintf("Hermes API returned HTTP %d", e.StatusCode) }
func (e *HTTPError) Is(target error) bool {
	return target == ErrNotFound && e.StatusCode == http.StatusNotFound
}

type Client struct{ HTTP *http.Client }
type responseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
	once   sync.Once
	err    error
}

func (b *responseBody) Close() error {
	b.once.Do(func() { b.cancel(); b.err = b.ReadCloser.Close() })
	return b.err
}
func endpoint(gateway, suffix string) (string, error) {
	u, err := url.Parse(gateway)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", errors.New("invalid internal Hermes HTTP endpoint")
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return "", errors.New("invalid Hermes endpoint path")
		}
	}
	relative, err := url.ParseRequestURI(suffix)
	if err != nil || relative.IsAbs() || !strings.HasPrefix(relative.Path, "/") {
		return "", errors.New("invalid Hermes API route")
	}
	u.Path = strings.TrimRight(u.Path, "/") + relative.Path
	u.RawPath = ""
	u.RawQuery = relative.RawQuery
	return u.String(), nil
}

// Request credentials are scoped to one runtime endpoint. Redirects are refused
// even when an injected client would follow them; no request is retried here.
func (c *Client) request(ctx context.Context, gateway, token, traffic, method, suffix string, body []byte, headers http.Header, stream bool) (*http.Response, error) {
	if token == "" {
		return nil, errors.New("Hermes API credential required")
	}
	address, err := endpoint(gateway, suffix)
	if err != nil {
		return nil, err
	}
	timeout := 15 * time.Second
	if stream {
		timeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	request, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		cancel()
		return nil, errors.New("invalid Hermes request")
	}
	// In particular, prevent Transport's transparent replay of keyed POST bodies.
	// Recovery observes the original run; it does not resubmit uncertain work.
	request.GetBody = nil
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("e2b-traffic-access-token", traffic)
	request.Header.Set("cube-traffic-access-token", traffic)
	if stream {
		request.Header.Set("Accept", "text/event-stream")
	} else {
		request.Header.Set("Accept", "application/json")
	}
	for key, values := range headers {
		for _, value := range values {
			request.Header.Add(key, value)
		}
	}
	client := http.Client{}
	if c != nil && c.HTTP != nil {
		client = *c.HTTP
	}
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		ctxErr := ctx.Err()
		cancel()
		if ctxErr != nil {
			return nil, ctxErr
		}
		return nil, errors.New("Hermes HTTP request failed")
	}
	response.Body = &responseBody{ReadCloser: response.Body, cancel: cancel}
	return response, nil
}
func boundedBody(response *http.Response, limit int) ([]byte, error) {
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, &HTTPError{StatusCode: response.StatusCode}
	}
	if response.ContentLength > int64(limit) {
		return nil, ErrResponseLimit
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, int64(limit)+1))
	if err != nil {
		return nil, errors.New("Hermes response body interrupted")
	}
	if len(data) > limit {
		return nil, ErrResponseLimit
	}
	return data, nil
}
