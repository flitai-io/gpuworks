package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/server/planning"
)

// Only the public catalog, README and current revision are readable through this
// endpoint. The control plane chooses the host and transport for every request.
var catalogRepo = `[a-zA-Z0-9_-][a-zA-Z0-9_.-]*`
var catalogREADME = regexp.MustCompile(`^/(` + catalogRepo + `/)?` + catalogRepo + `/resolve/` + catalogRepo + `/README\.md$`)
var catalogCommits = regexp.MustCompile(`^/api/v1/models/` + catalogRepo + `/` + catalogRepo + `/commits$`)

var (
	modelCatalogTotalTimeout         = 30 * time.Second
	modelCatalogAttemptHeaderTimeout = 5 * time.Second
	modelCatalogAttemptIdleTimeout   = 5 * time.Second
)

func catalogResource(source, path string) bool {
	switch source {
	case "modelscope":
		return path == "/openapi/v1/models" || catalogCommits.MatchString(path) || (strings.HasPrefix(path, "/models/") && catalogREADME.MatchString(strings.TrimPrefix(path, "/models")))
	case "huggingface":
		return path == "/api/models" || catalogREADME.MatchString(path)
	}
	return false
}

func (a *apiHandlers) modelCatalog(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	source, path := q.Get("source"), q.Get("path")
	if !catalogResource(source, path) {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "invalid catalog resource", map[string]any{"field": "path", "detail": "invalid catalog resource"})
		return
	}
	params := url.Values{}
	for _, key := range []string{"search", "filter", "sort", "filter.task", "filter.custom_tag", "page_number", "cursor", "pipeline_tag"} {
		if v := q.Get(key); v != "" {
			params.Set(key, v)
		}
	}
	switch {
	case path == "/api/models":
		params.Set("full", "true")
		params.Set("limit", "10")
	case path == "/openapi/v1/models":
		params.Set("page_size", "10")
	case catalogCommits.MatchString(path):
		params = url.Values{"Revision": {"master"}, "PageSize": {"1"}}
	default:
		params = url.Values{}
	}
	bases, err := planning.ServerFetchCandidates(a.d.Store, source, "")
	if err != nil {
		if containsProductCode(err, ErrorModelMetadataForbidden) {
			writeErr(w, http.StatusForbidden, err)
		} else {
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	outerCtx, outerCancel := context.WithTimeout(r.Context(), modelCatalogTotalTimeout)
	defer outerCancel()
	client := &http.Client{Transport: a.outboundTransport()}
	defer client.CloseIdleConnections()
	const limit = 4 << 20
	status := http.StatusBadGateway
	for _, base := range bases {
		if outerCtx.Err() != nil {
			break
		}
		target := strings.TrimSuffix(base, "/") + path
		if len(params) > 0 {
			target += "?" + params.Encode()
		}
		res := fetchModelCatalogCandidate(outerCtx, client, target, limit)
		if res.ok {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			if res.link != "" {
				w.Header().Set("X-Catalog-Link", res.link)
			}
			_, _ = w.Write(res.body)
			return
		}
		if res.err == nil && res.status >= 400 && res.status < 600 {
			status = res.status
		}
		if a.d.Log != nil && r.Context().Err() == nil {
			attrs := []any{
				"source", source,
				"path", path,
				"candidate", base,
				"duration_ms", res.duration.Milliseconds(),
				"timed_out", errors.Is(res.err, context.DeadlineExceeded),
			}
			if res.status != 0 {
				attrs = append(attrs, "http_status", res.status)
			}
			if res.bytesRead > 0 {
				attrs = append(attrs, "bytes_read", res.bytesRead)
			}
			if res.err != nil {
				attrs = append(attrs, "error", res.err)
			}
			a.d.Log.Warn("model catalog candidate failed", attrs...)
		}
	}
	w.WriteHeader(status)
}

type modelCatalogAttempt struct {
	ok        bool
	body      []byte
	link      string
	status    int
	bytesRead int64
	duration  time.Duration
	err       error
}

type modelCatalogIdleReader struct {
	body  io.Reader
	idle  time.Duration
	timer *time.Timer
}

func newModelCatalogIdleReader(body io.Reader, idle time.Duration, cancel context.CancelCauseFunc) *modelCatalogIdleReader {
	r := &modelCatalogIdleReader{body: body, idle: idle}
	if idle > 0 {
		r.timer = time.AfterFunc(idle, func() { cancel(context.DeadlineExceeded) })
	}
	return r
}

func (r *modelCatalogIdleReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if n > 0 && r.timer != nil {
		r.timer.Reset(r.idle)
	}
	return n, err
}

func (r *modelCatalogIdleReader) stop() {
	if r.timer != nil {
		r.timer.Stop()
	}
}

func fetchModelCatalogCandidate(outerCtx context.Context, client *http.Client, target string, limit int) modelCatalogAttempt {
	started := time.Now().UTC()
	candCtx, candCancel := context.WithCancelCause(outerCtx)
	defer candCancel(nil)

	req, err := http.NewRequestWithContext(candCtx, http.MethodGet, target, nil)
	if err != nil {
		return modelCatalogAttempt{duration: time.Since(started), err: err}
	}
	var headerTimer *time.Timer
	if modelCatalogAttemptHeaderTimeout > 0 {
		headerTimer = time.AfterFunc(modelCatalogAttemptHeaderTimeout, func() { candCancel(context.DeadlineExceeded) })
	}
	resp, err := client.Do(req)
	if headerTimer != nil {
		headerTimer.Stop()
	}
	if err != nil {
		return modelCatalogAttempt{duration: time.Since(started), err: classifyCatalogAttemptErr(candCtx, err)}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return modelCatalogAttempt{status: resp.StatusCode, duration: time.Since(started)}
	}
	var bodyReader io.Reader = resp.Body
	if modelCatalogAttemptIdleTimeout > 0 {
		ir := newModelCatalogIdleReader(resp.Body, modelCatalogAttemptIdleTimeout, candCancel)
		defer ir.stop()
		bodyReader = ir
	}
	body, err := io.ReadAll(io.LimitReader(bodyReader, int64(limit)+1))
	if err != nil {
		return modelCatalogAttempt{
			status:    resp.StatusCode,
			bytesRead: int64(len(body)),
			duration:  time.Since(started),
			err:       classifyCatalogAttemptErr(candCtx, err),
		}
	}
	if len(body) > limit {
		return modelCatalogAttempt{
			status:    resp.StatusCode,
			bytesRead: int64(len(body)),
			duration:  time.Since(started),
			err:       fmt.Errorf("catalog response exceeded %d bytes", limit),
		}
	}
	return modelCatalogAttempt{
		ok:        true,
		body:      body,
		link:      resp.Header.Get("Link"),
		status:    resp.StatusCode,
		bytesRead: int64(len(body)),
		duration:  time.Since(started),
	}
}

func classifyCatalogAttemptErr(candCtx context.Context, err error) error {
	if errors.Is(context.Cause(candCtx), context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", context.DeadlineExceeded, err)
	}
	return err
}
