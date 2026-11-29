package app

import (
	"context"
	"encoding/json"
	"fmt"
	"gpuworks.ai/cloud-agent/internal/store"
	"io"
	"net"
	"net/http"
	"time"
)

type Model = store.ModelSnapshot
type Host struct {
	Client *http.Client
	Token  string
}

func NewHost(socket, token string) *Host {
	return &Host{Client: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}, Token: token}
}
func (h *Host) Models(ctx context.Context) ([]Model, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r, e := http.NewRequestWithContext(ctx, "GET", "http://host/v1/models", nil)
	if e != nil {
		return nil, e
	}
	r.Header.Set("Authorization", "Bearer "+h.Token)
	resp, e := h.Client.Do(r)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("Host model catalog returned %d", resp.StatusCode)
	}
	var out struct {
		Models []Model `json:"models"`
	}
	e = json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out)
	return out.Models, e
}
func (h *Host) ModelBinding(ctx context.Context, id, epoch string) (Model, error) {
	models, e := h.Models(ctx)
	if e != nil {
		return Model{}, e
	}
	for _, m := range models {
		if m.DeploymentID == id && m.Ready && (epoch == "" || epoch == m.InstanceEpoch) {
			return m, nil
		}
	}
	return Model{}, fmt.Errorf("deployment is unavailable")
}

// InferenceClient shares only the authenticated UDS transport. Directory
// deadlines must never truncate prefill, tools, or an inference SSE stream.
func (h *Host) InferenceClient() *http.Client {
	return &http.Client{Transport: h.Client.Transport, Timeout: 30 * time.Minute}
}

// NewGwxHost uses the SDK's inherited, authenticated host connection.
func NewGwxHost(client *http.Client) *Host {
	return &Host{Client: &http.Client{Transport: gwxHostTransport{client}, Timeout: 30 * time.Second}}
}

type gwxHostTransport struct{ client *http.Client }

func (t gwxHostTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	request := r.Clone(r.Context())
	request.URL.Host = "gwx-host:80"
	request.URL.Path = "/host" + r.URL.Path
	request.URL.RawPath = ""
	request.Header.Del("Authorization")
	return t.client.Transport.RoundTrip(request)
}
