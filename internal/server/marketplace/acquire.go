package marketplace

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

type importGrant struct {
	Token    string    `json:"grant"`
	Expires  time.Time `json:"expires_at"`
	Filename string    `json:"filename"`
	Size     int64     `json:"size"`
}

var opaqueGrant = regexp.MustCompile(`^[A-Za-z0-9_-]{16,256}$`)

// The transport and HTTPS origin come exclusively from cluster policy.
// No incoming cookies, authorization, forwarding headers or hardware facts.
func (s *Service) deliveryRequest(ctx context.Context, h Hub, plan, path string, body []byte, headers http.Header, want int) (*http.Response, error) {
	return s.sendDelivery(ctx, s.client, h, plan, path, body, headers, want)
}

func (s *Service) sendDelivery(ctx context.Context, client *http.Client, h Hub, plan, path string, body []byte, headers http.Header, want int) (*http.Response, error) {
	if !s.allowed() || client == nil || h.Endpoint == "" {
		return nil, ErrOffline
	}
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
		headers.Set("Content-Type", "application/json")
	}
	docPath := "plans/" + url.PathEscape(plan) + "/" + path
	req, err := http.NewRequestWithContext(ctx, method, h.Endpoint+"/api/v1/"+docPath, bytes.NewReader(body))
	if err != nil {
		return nil, ErrHub
	}
	req.Header = headers
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		if !s.allowed() {
			return nil, ErrOffline
		}
		cause := err
		if errors.Is(context.Cause(ctx), context.DeadlineExceeded) || isTimeoutError(err) {
			cause = context.DeadlineExceeded
		}
		return nil, &fetchError{path: docPath, err: ErrUnavailable, cause: cause}
	}
	if !s.allowed() {
		resp.Body.Close()
		return nil, ErrOffline
	}
	if resp.StatusCode == want {
		return resp, nil
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return nil, errPlanMissing
	case http.StatusConflict:
		return nil, errReplaced
	case http.StatusGone:
		return nil, errDelisted
	case http.StatusUnprocessableEntity:
		return nil, ErrMismatch
	default:
		return nil, &fetchError{path: docPath, status: resp.StatusCode, err: ErrUnavailable}
	}
}

func (s *Service) issueGrant(ctx context.Context, d checkedRelease, nonce string, accepted []string) (importGrant, error) {
	var g importGrant
	body, _ := json.Marshal(struct {
		Release string   `json:"release_id"`
		SHA     string   `json:"file_sha"`
		Action  string   `json:"action"`
		Risks   []string `json:"accepted_risk_ids"`
	}{d.ReleaseID, d.FileSHA, "import", accepted})
	headers := make(http.Header)
	headers.Set("X-Import-Nonce", nonce)
	resp, err := s.deliveryRequest(ctx, d.trust.hub, d.PlanID, "grants", body, headers, http.StatusCreated)
	if err != nil {
		return g, err
	}
	defer resp.Body.Close()
	const limit = 4096
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		cause := err
		if errors.Is(context.Cause(ctx), context.DeadlineExceeded) || isTimeoutError(err) {
			cause = context.DeadlineExceeded
		}
		return g, &fetchError{path: "plans/" + url.PathEscape(d.PlanID) + "/grants", status: resp.StatusCode, read: int64(len(raw)), err: ErrUnavailable, cause: cause}
	}
	if len(raw) > limit || strictJSON(raw, &g) != nil || !opaqueGrant.MatchString(g.Token) || g.Size != d.Size || !s.now().Before(g.Expires) {
		return importGrant{}, ErrMismatch
	}
	return g, nil
}

// download opens the artifact stream. Response headers and mid-body idle stalls
// are bounded by the client's ordinary timeout, while an active slow transfer
// may continue until the ticket expires.
func (s *Service) download(ctx context.Context, d checkedRelease, headers http.Header, deadline time.Time) (*http.Response, context.Context, context.CancelCauseFunc, func(), error) {
	if s.client == nil {
		return nil, nil, nil, nil, ErrOffline
	}
	deadlineCtx, deadlineCancel := context.WithTimeout(ctx, deadline.Sub(s.now()))
	reqCtx, streamCancel := context.WithCancelCause(deadlineCtx)
	cleanup := func() {
		streamCancel(nil)
		deadlineCancel()
	}
	client := *s.client
	client.Timeout = 0
	if s.client.Timeout > 0 {
		started := time.AfterFunc(s.client.Timeout, func() { streamCancel(context.DeadlineExceeded) })
		defer started.Stop()
	}
	resp, err := s.sendDelivery(reqCtx, &client, d.trust.hub, d.PlanID, "download?release_id="+url.QueryEscape(d.ReleaseID), nil, headers, http.StatusOK)
	if err != nil {
		cleanup()
		return nil, nil, nil, nil, err
	}
	return resp, reqCtx, streamCancel, cleanup, nil
}

func logAcquireFailure(log *slog.Logger, d checkedRelease, err error, bytesRead int64, started time.Time) {
	if log == nil || err == nil || errors.Is(err, context.Canceled) || errors.Is(err, ErrOffline) {
		return
	}
	attrs := []any{
		"hub", d.Hub,
		"plan", d.PlanID,
		"release", d.ReleaseID,
		"endpoint", d.trust.hub.Endpoint,
		"bytes_read", bytesRead,
		"duration_ms", time.Since(started).Milliseconds(),
		"timed_out", errors.Is(err, context.DeadlineExceeded),
		"error", err,
	}
	var fe *fetchError
	if errors.As(err, &fe) {
		if fe.path != "" {
			attrs = append(attrs, "document", fe.path)
		}
		if fe.status != 0 {
			attrs = append(attrs, "http_status", fe.status)
		}
	}
	log.Warn("marketplace artifact acquire failed", attrs...)
}

// allowedReader stops a running transfer once the source is switched off.
type allowedReader struct {
	service *Service
	body    io.Reader
}

func (r allowedReader) Read(p []byte) (int, error) {
	if !r.service.allowed() {
		return 0, ErrOffline
	}
	return r.body.Read(p)
}

// Each call has a fresh nonce and makes one attempt. An interrupted stream
// must never be resumed with a consumed grant.
func (s *Service) acquire(ctx context.Context, d checkedRelease, accepted []string, deadline time.Time, report bool) ([]byte, string, error) {
	started := time.Now()
	if d.Size < 1 || d.Size > MaxArtifactBytes {
		return nil, "", ErrMismatch
	}
	var random [32]byte
	_, _ = rand.Read(random[:])
	nonce := b64.EncodeToString(random[:])
	grant, err := s.issueGrant(ctx, d, nonce, accepted)
	if err != nil {
		if errors.Is(err, ErrUnavailable) {
			logAcquireFailure(s.log, d, err, 0, started)
		}
		return nil, "", err
	}
	if !s.now().Before(deadline) {
		return nil, "", ErrExpired
	}
	headers := make(http.Header)
	headers.Set("X-Import-Nonce", nonce)
	headers.Set("X-Download-Grant", grant.Token)
	if report {
		headers.Set("X-Request-Import-Receipt", "true")
	}
	resp, reqCtx, streamCancel, cleanup, err := s.download(ctx, d, headers, deadline)
	if err != nil {
		if errors.Is(err, ErrUnavailable) {
			logAcquireFailure(s.log, d, err, 0, started)
		}
		return nil, "", err
	}
	defer cleanup()
	defer resp.Body.Close()
	expected := "application/yaml"
	if d.Format == "tar.gz" {
		expected = "application/gzip"
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || media != expected || resp.ContentLength != d.Size || len(resp.Header.Values("X-File-SHA256")) != 1 || resp.Header.Get("X-File-SHA256") != d.FileSHA {
		return nil, "", ErrMismatch
	}
	var body io.Reader = allowedReader{s, resp.Body}
	if s.client != nil && s.client.Timeout > 0 {
		pr := newProgressReader(body, s.client.Timeout, streamCancel)
		defer pr.stop()
		body = pr
	}
	data, err := io.ReadAll(io.LimitReader(body, d.Size+1))
	if errors.Is(err, ErrOffline) || !s.allowed() {
		return nil, "", ErrOffline
	}
	docPath := "plans/" + url.PathEscape(d.PlanID) + "/download?release_id=" + url.QueryEscape(d.ReleaseID)
	if err != nil {
		cause := err
		if errors.Is(context.Cause(reqCtx), context.DeadlineExceeded) || isTimeoutError(err) {
			cause = context.DeadlineExceeded
		}
		fe := &fetchError{path: docPath, status: resp.StatusCode, read: int64(len(data)), err: ErrUnavailable, cause: cause}
		logAcquireFailure(s.log, d, fe, int64(len(data)), started)
		return nil, "", fe
	}
	if int64(len(data)) < d.Size {
		fe := &fetchError{path: docPath, status: resp.StatusCode, read: int64(len(data)), err: ErrUnavailable, cause: io.ErrUnexpectedEOF}
		logAcquireFailure(s.log, d, fe, int64(len(data)), started)
		return nil, "", fe
	}
	if int64(len(data)) != d.Size || digest(data) != d.FileSHA {
		return nil, "", ErrMismatch
	}
	receipt := ""
	if report && len(resp.Header.Values("X-Import-Receipt")) == 1 {
		if value := resp.Header.Get("X-Import-Receipt"); opaqueGrant.MatchString(value) && value != nonce && value != grant.Token {
			receipt = value
		}
	}
	return data, receipt, nil
}

// Optional, best-effort accounting only after a new copy is durable.
// No credentials or nonce are forwarded. Receipt failures never undo a save.
func (s *Service) reportImport(ctx context.Context, d checkedRelease, receipt string) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	body, _ := json.Marshal(struct {
		Release string `json:"release_id"`
		Receipt string `json:"receipt"`
	}{d.ReleaseID, receipt})
	resp, err := s.deliveryRequest(ctx, d.trust.hub, d.PlanID, "import-receipts", body, make(http.Header), http.StatusNoContent)
	if err == nil {
		resp.Body.Close()
	}
}
