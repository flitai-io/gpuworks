package appplatform

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// The members of the built-in inference side (ADR 0151): deployments (an
// instance deploys platform models and stops, starts and deletes the
// deployments it created), benchmarks (it benchmarks deployments and reads
// and cancels its own runs) and read (it reads the directory of the
// platform's models and deployments). The handlers call api.AppInference,
// which goes through the console's own entry for every write; package app
// hands it over once the API's handlers exist (SetInference).

// Prefixes of the routes of each member.
const (
	deploymentsPrefix = apps.PlatformPathPrefix + "/v1/deployments"
	benchmarksPrefix  = apps.PlatformPathPrefix + "/v1/benchmarks"
	directoryPrefix   = apps.PlatformPathPrefix + "/v1/directory"
)

// Inference is the built-in inference side an app reaches, each call
// within the scope of the calling instance (api.AppInference).
type Inference interface {
	CreateDeployment(ctx context.Context, c dto.AppPlatformCaller, req dto.DeployRequest) (dto.AppPlatformDeployment, error)
	Deployments(ctx context.Context, c dto.AppPlatformCaller) ([]dto.AppPlatformDeployment, error)
	Deployment(ctx context.Context, c dto.AppPlatformCaller, id uint) (dto.AppPlatformDeployment, error)
	DeploymentAction(ctx context.Context, c dto.AppPlatformCaller, id uint, action string) (dto.AppPlatformDeployment, error)
	DeleteDeployment(ctx context.Context, c dto.AppPlatformCaller, id uint) error
	CreateBenchmark(ctx context.Context, c dto.AppPlatformCaller, req dto.AppPlatformBenchmarkRequest) (dto.AppPlatformBenchmark, error)
	Benchmarks(ctx context.Context, c dto.AppPlatformCaller) ([]dto.AppPlatformBenchmark, error)
	Benchmark(ctx context.Context, c dto.AppPlatformCaller, id uint) (dto.AppPlatformBenchmark, error)
	CancelBenchmark(ctx context.Context, c dto.AppPlatformCaller, id uint) (dto.AppPlatformBenchmark, error)
	DirectoryModels(ctx context.Context, q string, limit int) (dto.AppPlatformDirectory[dto.AppPlatformDirectoryModel], error)
	DirectoryDeployments(ctx context.Context, q string, limit int) (dto.AppPlatformDirectory[dto.AppPlatformDirectoryDeployment], error)
}

// Bounds of a directory listing.
const (
	defaultDirectoryLimit = 100
	maxDirectoryLimit     = 200
	maxDirectoryQuery     = 128
)

// SetInference sets the built-in inference side; until it is set its
// routes answer 503.
func (h *Handler) SetInference(i Inference) {
	h.inferenceMu.Lock()
	defer h.inferenceMu.Unlock()
	h.inference = i
}

func (h *Handler) inferenceSide(w http.ResponseWriter) Inference {
	h.inferenceMu.RLock()
	defer h.inferenceMu.RUnlock()
	if h.inference == nil {
		writeError(w, http.StatusServiceUnavailable, messages.ErrorServiceUnavailable, "the inference side is not served yet", nil)
	}
	return h.inference
}

func (h *Handler) inferenceRoutes(mux *http.ServeMux) {
	d, b := prefix+"deployments", prefix+"benchmarks"
	mux.HandleFunc("POST "+d, h.createDeployment)
	mux.HandleFunc("GET "+d, h.inferenceCall(func(ctx context.Context, i Inference, c dto.AppPlatformCaller, _ *http.Request) (any, error) {
		items, err := i.Deployments(ctx, c)
		return dto.NewList(items), err
	}))
	mux.HandleFunc("GET "+d+"/{id}", h.inferenceByID(func(ctx context.Context, i Inference, c dto.AppPlatformCaller, id uint) (any, error) {
		return i.Deployment(ctx, c, id)
	}))
	for _, action := range []string{"stop", "start"} {
		mux.HandleFunc("POST "+d+"/{id}/"+action, h.inferenceByID(func(ctx context.Context, i Inference, c dto.AppPlatformCaller, id uint) (any, error) {
			out, err := i.DeploymentAction(ctx, c, id, action)
			h.audit(c, "deployments."+action, id, err)
			return out, err
		}))
	}
	mux.HandleFunc("DELETE "+d+"/{id}", h.inferenceByID(func(ctx context.Context, i Inference, c dto.AppPlatformCaller, id uint) (any, error) {
		err := i.DeleteDeployment(ctx, c, id)
		h.audit(c, "deployments.delete", id, err)
		return nil, err
	}))
	mux.HandleFunc("POST "+b, h.createBenchmark)
	mux.HandleFunc("GET "+b, h.inferenceCall(func(ctx context.Context, i Inference, c dto.AppPlatformCaller, _ *http.Request) (any, error) {
		items, err := i.Benchmarks(ctx, c)
		return dto.NewList(items), err
	}))
	mux.HandleFunc("GET "+b+"/{id}", h.inferenceByID(func(ctx context.Context, i Inference, c dto.AppPlatformCaller, id uint) (any, error) {
		return i.Benchmark(ctx, c, id)
	}))
	mux.HandleFunc("POST "+b+"/{id}/cancel", h.inferenceByID(func(ctx context.Context, i Inference, c dto.AppPlatformCaller, id uint) (any, error) {
		out, err := i.CancelBenchmark(ctx, c, id)
		h.audit(c, "benchmarks.cancel", id, err)
		return out, err
	}))
	mux.HandleFunc("GET "+prefix+"directory/models", h.directory(func(ctx context.Context, i Inference, q string, limit int) (any, error) {
		return i.DirectoryModels(ctx, q, limit)
	}))
	mux.HandleFunc("GET "+prefix+"directory/deployments", h.directory(func(ctx context.Context, i Inference, q string, limit int) (any, error) {
		return i.DirectoryDeployments(ctx, q, limit)
	}))
}

// caller is who a request is from, as the inference side reads it: the
// instance, and no account (a write that may act for one reads it with
// actingFor).
func inferenceCaller(r *http.Request) dto.AppPlatformCaller {
	party := callerOf(r)
	return dto.AppPlatformCaller{InstanceID: party.ID, Name: party.Name}
}

type inferenceFn func(ctx context.Context, i Inference, c dto.AppPlatformCaller, r *http.Request) (any, error)

func (h *Handler) inferenceCall(fn inferenceFn) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		i := h.inferenceSide(w)
		if i == nil {
			return
		}
		out, err := fn(r.Context(), i, inferenceCaller(r), r)
		h.answer(w, http.StatusOK, out, err)
	}
}

func (h *Handler) inferenceByID(fn func(ctx context.Context, i Inference, c dto.AppPlatformCaller, id uint) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseUint(r.PathValue("id"), 10, 32)
		if err != nil || id == 0 {
			writeFieldInvalid(w, "id", "must be a positive integer")
			return
		}
		i := h.inferenceSide(w)
		if i == nil {
			return
		}
		out, err := fn(r.Context(), i, inferenceCaller(r), uint(id))
		if err == nil && out == nil {
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h.answer(w, http.StatusOK, out, err)
	}
}

// actingFor is the caller of a write, with the account a valid forwarded
// identity names; false when the identity is not valid (answered).
func (h *Handler) actingFor(w http.ResponseWriter, r *http.Request) (dto.AppPlatformCaller, bool) {
	c := inferenceCaller(r)
	id, ok := h.forwardedAccount(w, r, callerOf(r), false)
	c.UserID = id
	return c, ok
}

// decodeBody reads a strict JSON body into v, answering 400 or 413.
func decodeBody(w http.ResponseWriter, r *http.Request, v any, what string) bool {
	if err := decodeStrict(r, v); err != nil {
		var bad *errBody
		if errors.As(err, &bad) && bad.tooLarge {
			writeError(w, http.StatusRequestEntityTooLarge, messages.ErrorRequestTooLarge, "the request body is too large",
				map[string]any{"limit": requestBodyLimit})
			return false
		}
		writeError(w, http.StatusBadRequest, messages.ErrorBadRequest, "the request body is not "+what, nil)
		return false
	}
	return true
}

// createDeployment deploys a platform model with the console's create
// request, recorded as the instance's (and the account's it acts for).
func (h *Handler) createDeployment(w http.ResponseWriter, r *http.Request) {
	var req dto.DeployRequest
	if !decodeBody(w, r, &req, "a deployment request") {
		return
	}
	if req.ModelID == 0 {
		writeFieldInvalid(w, "model_id", "is required")
		return
	}
	c, ok := h.actingFor(w, r)
	if !ok {
		return
	}
	i := h.inferenceSide(w)
	if i == nil {
		return
	}
	out, err := i.CreateDeployment(r.Context(), c, req)
	h.audit(c, "deployments.create", out.ID, err)
	h.answer(w, http.StatusCreated, out, err)
}

// createBenchmark starts a benchmark of a deployment with the console's
// request for a managed target.
func (h *Handler) createBenchmark(w http.ResponseWriter, r *http.Request) {
	var req dto.AppPlatformBenchmarkRequest
	if !decodeBody(w, r, &req, "a benchmark request") {
		return
	}
	if req.DeploymentID == 0 {
		writeFieldInvalid(w, "deployment_id", "is required")
		return
	}
	c, ok := h.actingFor(w, r)
	if !ok {
		return
	}
	i := h.inferenceSide(w)
	if i == nil {
		return
	}
	out, err := i.CreateBenchmark(r.Context(), c, req)
	h.audit(c, "benchmarks.create", out.ID, err)
	h.answer(w, http.StatusAccepted, out, err)
}

// directory answers a bounded listing: ?q= filters as the console's list
// does, ?limit= (1-200, default 100) bounds it.
func (h *Handler) directory(fn func(ctx context.Context, i Inference, q string, limit int) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		limit := defaultDirectoryLimit
		if raw := query.Get("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > maxDirectoryLimit {
				writeFieldInvalid(w, "limit", "must be an integer from 1 to 200")
				return
			}
			limit = n
		}
		q := strings.TrimSpace(query.Get("q"))
		if len(q) > maxDirectoryQuery {
			writeFieldInvalid(w, "q", "must be at most 128 bytes")
			return
		}
		i := h.inferenceSide(w)
		if i == nil {
			return
		}
		out, err := fn(r.Context(), i, q, limit)
		h.answer(w, http.StatusOK, out, err)
	}
}

// audit records one write of the inference side: which instance, for
// which account, what, on which object and how it ended (never a body).
func (h *Handler) audit(c dto.AppPlatformCaller, action string, id uint, err error) {
	result, code := "ok", ""
	var product *messages.ProductError
	switch {
	case errors.As(err, &product):
		result, code = "refused", product.Code()
	case err != nil:
		result = "failed"
	}
	h.log.Info("app platform write", "audit", true, "instance", c.Name, "instance_id", c.InstanceID, "user_id", c.UserID,
		"action", action, "object_id", id, "result", result, "code", code)
}

// inferenceMember is the member of the inference side path belongs to, and
// its capability; empty for another path.
func inferenceMember(path string) (string, string) {
	for _, m := range []struct{ prefix, member string }{
		{deploymentsPrefix, appspec.PlatformDeployments}, {benchmarksPrefix, appspec.PlatformBenchmarks}, {directoryPrefix, appspec.PlatformRead},
	} {
		if path == m.prefix || strings.HasPrefix(path, m.prefix+"/") {
			return m.member, appspec.PlatformCapability(m.member)
		}
	}
	return "", ""
}
