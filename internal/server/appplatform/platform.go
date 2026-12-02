// Package appplatform serves the platform API for apps (docs/reference/
// app-format.md "Platform API", ADR 0117): an app instance whose file
// declares x-gpuworks.platform: [jobs], and which an administrator granted
// it, starts and manages its own instance's job runs at
// ${GPUWORKS_PLATFORM_URL}/v1/ on its node-local endpoint. Requests arrive
// as gateway streams (apps.Gateway hands those below /platform here); the
// handler authenticates the instance by its platform token, scopes every
// request to that instance, and calls the same apps.Service methods the
// console's routes call: there is no second code path for validation or
// claiming. It depends on narrow interfaces only; package app wires it.
package appplatform

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Parties says who an instance is: the caller a gateway stream names.
type Parties interface {
	CallPartyByID(id string) (apps.CallParty, bool)
}

// Jobs are the job run methods an app reaches, each scoped to its own
// instance (apps.Service).
type Jobs interface {
	PlatformNodes(ctx context.Context, instanceID string) ([]dto.AppPlatformNode, error)
	JobOptions(ctx context.Context, instanceID, job string) (dto.AppJobOptions, error)
	PlatformCreateJobRun(ctx context.Context, instanceID string, req dto.AppJobRunCreateRequest, userID uint) (dto.AppJobRun, error)
	JobRuns(ctx context.Context, instanceID string, q dto.AppJobRunQuery) ([]dto.AppJobRun, error)
	PlatformJobRun(ctx context.Context, instanceID, id string) (dto.AppJobRun, error)
	PlatformCancelJobRun(ctx context.Context, instanceID, id string) (dto.AppJobRun, error)
	PlatformDeleteJobRun(ctx context.Context, instanceID, id string) error
	PlatformJobRunNodeUUID(ctx context.Context, instanceID, id string, rank int) (string, error)
	JobRunGroup(ctx context.Context, instanceID, group string) (dto.AppJobRunGroup, error)
	CancelJobRunGroup(ctx context.Context, instanceID, group string) (dto.AppJobRunGroupCancel, error)
}

// Logs opens the container logs of a job run's rank on its node (the hub's
// logtail stream; the logs are followed while the container runs).
type Logs interface {
	OpenAppJobLogs(ctx context.Context, nodeUUID, ref string) (proto.AppLogsAnswer, net.Conn, error)
}

// Keys derive each instance's platform token from the server's master
// secret, as appentry.CallKeys derive its apps token, under a label of their
// own: neither token is accepted where the other is.
type Keys struct{ root []byte }

// keysDomain separates the platform token root from every other key the
// master secret derives.
const keysDomain = "gpuworks app platform v1"

// TokenPrefix starts every platform token, so a leaked one is recognized.
const TokenPrefix = "gwplat_"

// NewKeys derives the token root from master (the server's master.key).
func NewKeys(master string) Keys {
	m := hmac.New(sha256.New, []byte(master))
	m.Write([]byte(keysDomain))
	return Keys{root: m.Sum(nil)}
}

// Token is instance instanceID's platform token in generation generation:
// TokenPrefix + hex(HMAC-SHA256(root, "app-platform:<ID>:<generation>")).
// Empty without a root.
func (k Keys) Token(instanceID string, generation int64) string {
	if len(k.root) == 0 {
		return ""
	}
	m := hmac.New(sha256.New, k.root)
	m.Write([]byte("app-platform:" + instanceID + ":" + strconv.FormatInt(generation, 10)))
	return TokenPrefix + hex.EncodeToString(m.Sum(nil))
}

// Limits of the platform API, per instance.
const (
	// RequestsPerSecond and RequestBurst bound how fast one instance calls
	// the platform API.
	RequestsPerSecond = 20
	RequestBurst      = 40
	// requestBodyLimit bounds a request body (a run's parameters).
	requestBodyLimit = 256 << 10
	// rateEntriesMax bounds the instances whose rate is remembered.
	rateEntriesMax = 4096
)

// Options assemble a Handler.
type Options struct {
	Parties Parties
	Jobs    Jobs
	Logs    Logs
	Keys    Keys
	// Identity is an instance's identity secret: what a forwarded
	// X-GPUWorks-On-Behalf-Of is verified with.
	Identity func(instanceID string) string
	Log      *slog.Logger
}

// Handler serves the platform API.
type Handler struct {
	parties  Parties
	jobs     Jobs
	logs     Logs
	keys     Keys
	identity func(instanceID string) string
	log      *slog.Logger
	mux      *http.ServeMux
	now      func() time.Time

	rateMu sync.Mutex
	rates  map[string]*bucket
}

// bucket is one instance's token bucket.
type bucket struct {
	tokens float64
	at     time.Time
}

// New builds the handler.
func New(o Options) *Handler {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	h := &Handler{parties: o.Parties, jobs: o.Jobs, logs: o.Logs, keys: o.Keys, identity: o.Identity, log: o.Log, now: time.Now,
		rates: map[string]*bucket{}}
	h.mux = h.routes()
	return h
}

// caller is the instance a request is from, once authenticated.
type caller struct {
	party apps.CallParty
}

type callerKey struct{}

func callerOf(r *http.Request) apps.CallParty {
	c, _ := r.Context().Value(callerKey{}).(caller)
	return c.party
}

// Serve serves one request an app made below /platform on its node-local
// endpoint (apps.Gateway): it authenticates the instance whose endpoint
// the request came through by its platform token, checks that the instance
// declares and was granted the platform API, bounds its rate, and serves
// the route, logging one line (instance, route, status, duration; never a
// token, a query or a body).
func (h *Handler) Serve(w http.ResponseWriter, r *http.Request, from apps.CallFrom) {
	started := h.now()
	rw := &statusWriter{ResponseWriter: w}
	route := "unauthenticated"
	defer func() {
		h.log.Info("app platform call", "instance", from.InstanceID, "route", route, "method", r.Method,
			"status", rw.statusCode(), "duration_ms", h.now().Sub(started).Seconds()*1000)
	}()
	party, ok := h.parties.CallPartyByID(from.InstanceID)
	want := ""
	if ok && party.NodeUUID == from.NodeUUID {
		want = h.keys.Token(party.ID, party.Generation)
	}
	presented, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if want == "" || !hmac.Equal([]byte(strings.TrimSpace(presented)), []byte(want)) {
		writeError(rw, http.StatusUnauthorized, messages.ErrorAppPlatformTokenInvalid, "missing or invalid platform token", nil)
		return
	}
	if !party.Platform {
		if slices.Contains(party.Ungranted, appspec.CapPlatformJobs) {
			writeError(rw, http.StatusForbidden, messages.ErrorAppGrantMissing, "app "+party.App+" was not granted the platform API",
				map[string]any{"app": party.App, "capability": appspec.CapPlatformJobs})
			return
		}
		writeError(rw, http.StatusForbidden, messages.ErrorAppPlatformNotPermitted,
			"instance "+party.Name+" does not declare x-gpuworks.platform: [jobs]", map[string]any{"name": party.Name})
		return
	}
	if !h.admit(party.ID) {
		rw.Header().Set("Retry-After", "1")
		writeError(rw, http.StatusTooManyRequests, messages.ErrorAppPlatformBusy, "too many platform API requests",
			map[string]any{"name": party.Name, "rate": RequestsPerSecond})
		return
	}
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = http.MaxBytesReader(rw, r.Body, requestBodyLimit)
	}
	_, pattern := h.mux.Handler(r)
	route = pattern
	if route == "" {
		route = "unknown"
	}
	h.mux.ServeHTTP(rw, r.WithContext(context.WithValue(r.Context(), callerKey{}, caller{party: party})))
}

// admit takes a token from the instance's bucket.
func (h *Handler) admit(instanceID string) bool {
	h.rateMu.Lock()
	defer h.rateMu.Unlock()
	now := h.now()
	b, ok := h.rates[instanceID]
	if !ok {
		if len(h.rates) >= rateEntriesMax {
			h.rates = map[string]*bucket{}
		}
		b = &bucket{tokens: RequestBurst, at: now}
		h.rates[instanceID] = b
	}
	b.tokens = min(RequestBurst, b.tokens+now.Sub(b.at).Seconds()*RequestsPerSecond)
	b.at = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// statusWriter records the status a handler wrote.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) statusCode() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}
