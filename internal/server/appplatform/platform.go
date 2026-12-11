// Package appplatform serves the platform API for apps (docs/reference/
// app-format.md "Platform API", ADR 0149): an app instance whose file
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
	// RunParty is the instance a job run's endpoint acts as (false once
	// the run ended, or for a node that holds no rank of it).
	RunParty(runID, nodeUUID string) (apps.CallParty, bool)
}

// Jobs are the job run methods an app reaches, each scoped to its own
// instance (apps.Service).
type Jobs interface {
	PlatformNodes(ctx context.Context, instanceID string) ([]dto.AppPlatformNode, error)
	JobOptionsForModels(ctx context.Context, instanceID, job string, models []string) (dto.AppJobOptions, error)
	PlatformCreateJobRun(ctx context.Context, instanceID string, req dto.AppJobRunCreateRequest, userID uint) (dto.AppJobRun, error)
	JobRuns(ctx context.Context, instanceID string, q dto.AppJobRunQuery) ([]dto.AppJobRun, error)
	PlatformJobRun(ctx context.Context, instanceID, id string) (dto.AppJobRun, error)
	PlatformCancelJobRun(ctx context.Context, instanceID, id string) (dto.AppJobRun, error)
	PlatformDeleteJobRun(ctx context.Context, instanceID, id string) error
	PlatformJobRunNodeUUID(ctx context.Context, instanceID, id string, rank int) (string, error)
	WaitJobRunGroup(ctx context.Context, instanceID, group, since string, wait time.Duration) (dto.AppJobRunGroup, error)
	CancelJobRunGroup(ctx context.Context, instanceID, group string) (dto.AppJobRunGroupCancel, error)
}

// Models are the model methods an app reaches (x-gpuworks.platform:
// [models]), each scoped to its own instance (apps.Service).
type Models interface {
	PlatformRegisterModel(ctx context.Context, instanceID string, req dto.AppPlatformModelRequest) (dto.AppPlatformModel, error)
	PlatformModels(ctx context.Context, instanceID string) ([]dto.AppPlatformModel, error)
	PlatformModel(ctx context.Context, instanceID string, id uint) (dto.AppPlatformModel, error)
	PlatformDeleteModel(ctx context.Context, instanceID string, id uint) error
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

// RunToken is job run runID's platform token: TokenPrefix +
// hex(HMAC-SHA256(root, "app-platform-run:<run ID>")). It works while the
// run has not ended. Empty without a root.
func (k Keys) RunToken(runID string) string { return k.derive(TokenPrefix, "app-platform-run:"+runID) }

// RunGatewayKeyPrefix starts a job run's gateway key.
const RunGatewayKeyPrefix = "sk-gwjob-"

// RunGatewayKey is job run runID's key to the model gateway on its
// endpoint: RunGatewayKeyPrefix + hex(HMAC-SHA256(root,
// "app-job-gateway:<run ID>")). The gateway admits it only for that run
// while it has not ended, and calls the models as the run's instance.
func (k Keys) RunGatewayKey(runID string) string {
	return k.derive(RunGatewayKeyPrefix, "app-job-gateway:"+runID)
}

func (k Keys) derive(prefix, label string) string {
	if len(k.root) == 0 {
		return ""
	}
	m := hmac.New(sha256.New, k.root)
	m.Write([]byte(label))
	return prefix + hex.EncodeToString(m.Sum(nil))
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
	Models  Models
	Logs    Logs
	// Workspaces are the workspace methods (x-gpuworks.platform:
	// [workspaces]); Entry opens their ports. Nil answers 404.
	Workspaces Workspaces
	Entry      WorkspaceEntry
	Keys       Keys
	// Identity is an instance's identity secret: what a forwarded
	// X-GPUWorks-On-Behalf-Of is verified with.
	Identity func(instanceID string) string
	Log      *slog.Logger
}

// Handler serves the platform API.
type Handler struct {
	parties  Parties
	jobs     Jobs
	models   Models
	logs     Logs
	ws       Workspaces
	entry    WorkspaceEntry
	keys     Keys
	identity func(instanceID string) string
	log      *slog.Logger
	mux      *http.ServeMux
	now      func() time.Time

	rateMu sync.Mutex
	rates  map[string]*bucket

	// inference is the built-in inference side (SetInference).
	inferenceMu sync.RWMutex
	inference   Inference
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
	h := &Handler{parties: o.Parties, jobs: o.Jobs, models: o.Models, logs: o.Logs, ws: o.Workspaces, entry: o.Entry, keys: o.Keys, identity: o.Identity, log: o.Log, now: time.Now,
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
	party, ok := h.party(from)
	want := ""
	switch {
	case ok && party.RunID != "":
		want = h.keys.RunToken(party.RunID)
	case ok && party.NodeUUID == from.NodeUUID:
		want = h.keys.Token(party.ID, party.Generation)
	}
	presented, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if want == "" || !hmac.Equal([]byte(strings.TrimSpace(presented)), []byte(want)) {
		writeError(rw, http.StatusUnauthorized, messages.ErrorAppPlatformTokenInvalid, "missing or invalid platform token", nil)
		return
	}
	if refused := memberRefusal(party, r.URL.Path); refused != nil {
		writeError(rw, refused.status, refused.code, refused.message, refused.params)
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

// party is who a request is from: the instance whose endpoint it came
// through, or the instance a job run's endpoint acts as.
func (h *Handler) party(from apps.CallFrom) (apps.CallParty, bool) {
	if from.RunID != "" {
		return h.parties.RunParty(from.RunID, from.NodeUUID)
	}
	return h.parties.CallPartyByID(from.InstanceID)
}

type refusal struct {
	status  int
	code    string
	message string
	params  map[string]any
}

// modelsPrefix starts the routes of the models member.
const modelsPrefix = apps.PlatformPathPrefix + "/v1/models"

// memberRefusal refuses a request to a platform API member the caller does
// not declare on its service, or was not granted: models below
// modelsPrefix, jobs everywhere else.
func memberRefusal(party apps.CallParty, path string) *refusal {
	if member, capability := inferenceMember(path); member != "" {
		return inferenceRefusal(party, member, capability)
	}
	member, capability, allowed := appspec.PlatformJobs, appspec.CapPlatformJobs, party.Platform
	switch {
	case path == modelsPrefix || strings.HasPrefix(path, modelsPrefix+"/"):
		member, capability, allowed = appspec.PlatformModels, appspec.CapPlatformModels, party.PlatformModels
	case path == workspacesPrefix || strings.HasPrefix(path, workspacesPrefix+"/"):
		member, capability, allowed = appspec.PlatformWorkspaces, appspec.CapPlatformWorkspaces, party.PlatformWorkspaces
	}
	if allowed {
		return nil
	}
	declared := slices.Contains(party.DeclaresPlatform, member)
	if declared || (party.RunID == "" && slices.Contains(party.Ungranted, capability)) {
		return &refusal{http.StatusForbidden, messages.ErrorAppGrantMissing, "app " + party.App + " was not granted " + capability,
			map[string]any{"app": party.App, "capability": capability}}
	}
	code := messages.ErrorAppPlatformNotPermitted
	if member == appspec.PlatformModels {
		code = messages.ErrorAppPlatformModelsNotPermitted
	}
	if member == appspec.PlatformWorkspaces {
		code = messages.ErrorAppPlatformWorkspacesNotPermitted
	}
	return &refusal{http.StatusForbidden, code, "instance " + party.Name + " does not declare x-gpuworks.platform: [" + member + "]",
		map[string]any{"name": party.Name}}
}

// inferenceRefusal refuses a request to a member of the inference side the
// caller does not declare (APP_PLATFORM_MEMBER_NOT_PERMITTED), or was not
// granted (APP_GRANT_MISSING).
func inferenceRefusal(party apps.CallParty, member, capability string) *refusal {
	if slices.Contains(party.PlatformInference, member) {
		return nil
	}
	if slices.Contains(party.DeclaresPlatform, member) || (party.RunID == "" && slices.Contains(party.Ungranted, capability)) {
		return &refusal{http.StatusForbidden, messages.ErrorAppGrantMissing, "app " + party.App + " was not granted " + capability,
			map[string]any{"app": party.App, "capability": capability}}
	}
	return &refusal{http.StatusForbidden, messages.ErrorAppPlatformMemberNotPermitted,
		"instance " + party.Name + " does not declare x-gpuworks.platform: [" + member + "]",
		map[string]any{"name": party.Name, "member": member}}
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
