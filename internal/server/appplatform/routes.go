package appplatform

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// prefix is where the routes are: ${GPUWORKS_PLATFORM_URL}/v1/.
const prefix = apps.PlatformPathPrefix + "/v1/"

// Bounds of a log tail.
const (
	defaultLogTail = 200
	maxLogTail     = 200
	maxLogBytes    = 1 << 20
	// logQuiet is how long a tail waits for more lines before it answers;
	// logWait bounds the whole read (a running container's logs follow).
	logQuiet = 500 * time.Millisecond
	logWait  = 5 * time.Second
)

func (h *Handler) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+prefix+"nodes", h.nodes)
	mux.HandleFunc("GET "+prefix+"job-options", h.jobOptions)
	mux.HandleFunc("POST "+prefix+"job-runs", h.createRun)
	mux.HandleFunc("GET "+prefix+"job-runs", h.listRuns)
	mux.HandleFunc("GET "+prefix+"job-runs/{id}", h.getRun)
	mux.HandleFunc("POST "+prefix+"job-runs/{id}/cancel", h.cancelRun)
	mux.HandleFunc("DELETE "+prefix+"job-runs/{id}", h.deleteRun)
	mux.HandleFunc("GET "+prefix+"job-runs/{id}/logs", h.runLogs)
	mux.HandleFunc("GET "+prefix+"job-run-groups/{group}", h.getGroup)
	mux.HandleFunc("POST "+prefix+"job-run-groups/{group}/cancel", h.cancelGroup)
	mux.HandleFunc("GET "+prefix+"models", h.listModels)
	mux.HandleFunc("POST "+prefix+"models", h.registerModel)
	mux.HandleFunc("DELETE "+prefix+"models/{id}", h.deleteModel)
	mux.HandleFunc("GET "+prefix+"models/{id}", h.getModel)
	h.workspaceRoutes(mux)
	h.inferenceRoutes(mux)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, messages.ErrorNotFound, "no platform API route "+r.Method+" "+r.URL.Path, nil)
	})
	return mux
}

func (h *Handler) nodes(w http.ResponseWriter, r *http.Request) {
	out, err := h.jobs.PlatformNodes(r.Context(), callerOf(r).ID)
	h.answer(w, http.StatusOK, dto.NewList(out), err)
}

func (h *Handler) jobOptions(w http.ResponseWriter, r *http.Request) {
	job := strings.TrimSpace(r.URL.Query().Get("job"))
	if job == "" {
		writeFieldInvalid(w, "job", "is required")
		return
	}
	out, err := h.jobs.JobOptionsForModels(r.Context(), callerOf(r).ID, job, r.URL.Query()["model"])
	h.answer(w, http.StatusOK, out, err)
}

// createRun starts a run for the calling instance's app, recorded as
// created by the app and, when the request forwards a valid identity of
// the account the app serves (appentry.OnBehalfOfHeader), for that account.
func (h *Handler) createRun(w http.ResponseWriter, r *http.Request) {
	var req dto.AppJobRunCreateRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, messages.ErrorRequestTooLarge, "the request body is too large",
				map[string]any{"limit": requestBodyLimit})
			return
		}
		writeError(w, http.StatusBadRequest, messages.ErrorBadRequest, "the request body is not a job run request", nil)
		return
	}
	if strings.TrimSpace(req.Job) == "" {
		writeFieldInvalid(w, "job", "is required")
		return
	}
	userID, ok := h.forwardedAccount(w, r, callerOf(r), false)
	if !ok {
		return
	}
	out, err := h.jobs.PlatformCreateJobRun(r.Context(), callerOf(r).ID, req, userID)
	h.answer(w, http.StatusCreated, out, err)
}

// onBehalfOf verifies a forwarded identity: signed for the calling
// instance, recent enough, an account's. It returns the account, or why
// not (signature, expired, instance, subject).
func (h *Handler) onBehalfOf(party apps.CallParty, value string) (uint, string) {
	secret := ""
	if h.identity != nil {
		secret = h.identity(party.ID)
	}
	id, err := appentry.VerifyForwarded(value, secret, h.now())
	switch {
	case errors.Is(err, appentry.ErrIdentityExpired):
		return 0, "expired"
	case errors.Is(err, appentry.ErrIdentityNotAccount):
		return 0, "subject"
	case err != nil:
		return 0, "signature"
	case id.Instance != party.Name:
		return 0, "instance"
	}
	return id.UserID, ""
}

var runStates = []string{proto.AppJobWaiting, proto.AppJobPending, proto.AppJobPulling, proto.AppJobRunning, proto.AppJobCanceling,
	proto.AppJobSucceeded, proto.AppJobFailed, proto.AppJobCanceled}

func (h *Handler) listRuns(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	q := dto.AppJobRunQuery{Before: query.Get("before"), Group: query.Get("group")}
	switch query.Get("include") {
	case "":
	case "result":
		q.FullResults = true
	default:
		writeFieldInvalid(w, "include", "must be result")
		return
	}
	if raw := query.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > apps.MaxJobRunPage {
			writeFieldInvalid(w, "limit", "must be an integer from 1 to 200")
			return
		}
		q.Limit = n
	}
	for _, raw := range query["state"] {
		for _, state := range strings.Split(raw, ",") {
			state = strings.TrimSpace(state)
			if !slices.Contains(runStates, state) {
				writeFieldInvalid(w, "state", "must be one of "+strings.Join(runStates, ", "))
				return
			}
			q.States = append(q.States, state)
		}
	}
	runs, err := h.jobs.JobRuns(r.Context(), callerOf(r).ID, q)
	if runs == nil {
		runs = []dto.AppJobRun{}
	}
	h.answer(w, http.StatusOK, dto.CursorPage[dto.AppJobRun]{Items: runs}, err)
}

func (h *Handler) getRun(w http.ResponseWriter, r *http.Request) {
	out, err := h.jobs.PlatformJobRun(r.Context(), callerOf(r).ID, r.PathValue("id"))
	h.answer(w, http.StatusOK, out, err)
}

func (h *Handler) cancelRun(w http.ResponseWriter, r *http.Request) {
	out, err := h.jobs.PlatformCancelJobRun(r.Context(), callerOf(r).ID, r.PathValue("id"))
	h.answer(w, http.StatusOK, out, err)
}

func (h *Handler) deleteRun(w http.ResponseWriter, r *http.Request) {
	if err := h.jobs.PlatformDeleteJobRun(r.Context(), callerOf(r).ID, r.PathValue("id")); err != nil {
		h.answer(w, 0, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// getGroup answers a run group's summary; with wait_seconds (1-60) and
// since (a summary's marker) it answers once the summary's marker differs
// from since, or when the wait ends, whichever comes first.
func (h *Handler) getGroup(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	wait := 0
	if raw := query.Get("wait_seconds"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > apps.MaxGroupWaitSeconds {
			writeFieldInvalid(w, "wait_seconds", "must be an integer from 1 to 60")
			return
		}
		wait = n
	}
	out, err := h.jobs.WaitJobRunGroup(r.Context(), callerOf(r).ID, r.PathValue("group"), query.Get("since"), time.Duration(wait)*time.Second)
	h.answer(w, http.StatusOK, out, err)
}

func (h *Handler) listModels(w http.ResponseWriter, r *http.Request) {
	if mine := r.URL.Query().Get("mine"); mine != "" && mine != "true" {
		writeFieldInvalid(w, "mine", "must be true")
		return
	}
	out, err := h.models.PlatformModels(r.Context(), callerOf(r).ID)
	if out == nil {
		out = []dto.AppPlatformModel{}
	}
	h.answer(w, http.StatusOK, dto.NewList(out), err)
}

// registerModel registers a directory of the caller's data as a platform
// model.
func (h *Handler) registerModel(w http.ResponseWriter, r *http.Request) {
	var req dto.AppPlatformModelRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, messages.ErrorRequestTooLarge, "the request body is too large",
				map[string]any{"limit": requestBodyLimit})
			return
		}
		writeError(w, http.StatusBadRequest, messages.ErrorBadRequest, "the request body is not a model registration", nil)
		return
	}
	out, err := h.models.PlatformRegisterModel(r.Context(), callerOf(r).ID, req)
	h.answer(w, http.StatusCreated, out, err)
}

// getModel answers a model the caller registered.
func (h *Handler) getModel(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 32)
	if err != nil || id == 0 {
		writeFieldInvalid(w, "id", "must be a model ID")
		return
	}
	out, err := h.models.PlatformModel(r.Context(), callerOf(r).ID, uint(id))
	h.answer(w, http.StatusOK, out, err)
}

func (h *Handler) deleteModel(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 32)
	if err != nil || id == 0 {
		writeFieldInvalid(w, "id", "must be a model ID")
		return
	}
	if err := h.models.PlatformDeleteModel(r.Context(), callerOf(r).ID, uint(id)); err != nil {
		h.answer(w, 0, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) cancelGroup(w http.ResponseWriter, r *http.Request) {
	out, err := h.jobs.CancelJobRunGroup(r.Context(), callerOf(r).ID, r.PathValue("group"))
	h.answer(w, http.StatusOK, out, err)
}

// runLogs answers the last lines (?tail=, 1-200, default 200) of a rank's
// container logs (?rank=, default 0) as plain text: what the node has now,
// not a stream. An app shows the console's run page for live logs.
func (h *Handler) runLogs(w http.ResponseWriter, r *http.Request) {
	rank, tail := 0, defaultLogTail
	for _, p := range []struct {
		name     string
		dst      *int
		min, max int
	}{{"rank", &rank, 0, 1 << 20}, {"tail", &tail, 1, maxLogTail}} {
		if raw := r.URL.Query().Get(p.name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < p.min || n > p.max {
				writeFieldInvalid(w, p.name, "must be an integer from "+strconv.Itoa(p.min)+" to "+strconv.Itoa(p.max))
				return
			}
			*p.dst = n
		}
	}
	id := r.PathValue("id")
	nodeUUID, err := h.jobs.PlatformJobRunNodeUUID(r.Context(), callerOf(r).ID, id, rank)
	if err != nil {
		h.answer(w, 0, nil, err)
		return
	}
	if h.logs == nil {
		writeError(w, http.StatusServiceUnavailable, proto.ErrorAppJobLogsUnavailable, "logs are not available on this server",
			map[string]any{"id": id, "rank": rank})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), logWait)
	defer cancel()
	answer, conn, err := h.logs.OpenAppJobLogs(ctx, nodeUUID, id)
	if err != nil || answer.Code != "" {
		code, status := proto.ErrorAppJobLogsUnavailable, http.StatusServiceUnavailable
		if answer.Code == proto.ErrorAppJobLogsNone {
			code, status = proto.ErrorAppJobLogsNone, http.StatusNotFound
		}
		writeError(w, status, code, "the logs of rank "+strconv.Itoa(rank)+" of job run "+id+" cannot be read",
			map[string]any{"id": id, "rank": rank})
		return
	}
	lines := readTail(ctx, conn, tail)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	for _, line := range lines {
		_, _ = io.WriteString(w, line+"\n")
	}
}

// readTail reads what the stream holds now, until it has been quiet for
// logQuiet, ends, or ctx does, and returns its last n lines (at most
// maxLogBytes of them). It closes conn.
func readTail(ctx context.Context, conn interface {
	io.ReadCloser
	SetReadDeadline(time.Time) error
}, n int) []string {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	var lines []string
	size := 0
	for {
		_ = conn.SetReadDeadline(time.Now().Add(logQuiet))
		if !sc.Scan() {
			break
		}
		line := sc.Text()
		lines = append(lines, line)
		size += len(line) + 1
		for len(lines) > n || (size > maxLogBytes && len(lines) > 1) {
			size -= len(lines[0]) + 1
			lines = lines[1:]
		}
	}
	return lines
}

// statusOf is the HTTP status of a product error of the job run methods:
// the console's routes answer the same codes with the same statuses
// (api.appErrorStatus, api.appJobErrorStatus).
var statusOf = map[string]int{
	messages.ErrorAppInstanceNotFound:               http.StatusNotFound,
	messages.ErrorAppNotInstalled:                   http.StatusNotFound,
	messages.ErrorAppJobNotFound:                    http.StatusNotFound,
	messages.ErrorAppJobRunNotFound:                 http.StatusNotFound,
	messages.ErrorAppJobRankNotFound:                http.StatusNotFound,
	messages.ErrorAppJobGroupNotFound:               http.StatusNotFound,
	messages.ErrorAppJobParamsInvalid:               http.StatusUnprocessableEntity,
	messages.ErrorAppJobGPUsInvalid:                 http.StatusBadRequest,
	messages.ErrorAppJobRanksInvalid:                http.StatusBadRequest,
	messages.ErrorAppJobRankGPUsMismatch:            http.StatusBadRequest,
	messages.ErrorAppJobGroupInvalid:                http.StatusBadRequest,
	messages.ErrorAppJobWaitInvalid:                 http.StatusBadRequest,
	messages.ErrorAppJobModelNotFound:               http.StatusNotFound,
	messages.ErrorAppModelSourceInvalid:             http.StatusBadRequest,
	messages.ErrorAppModelNotFound:                  http.StatusNotFound,
	messages.ErrorFieldInvalid:                      http.StatusBadRequest,
	messages.ErrorAppGrantMissing:                   http.StatusForbidden,
	messages.ErrorComputeNetworkAcceleratorRequired: http.StatusConflict,
}

// fieldProblems is an error that lists field-level problems (invalid
// parameters).
type fieldProblems interface {
	FieldProblems() []dto.AppProblem
}

// answer writes v with status, or err as the console's routes would.
func (h *Handler) answer(w http.ResponseWriter, status int, v any, err error) {
	if err == nil {
		writeJSON(w, status, v)
		return
	}
	var problems fieldProblems
	var product *messages.ProductError
	switch {
	case errors.As(err, &problems) && errors.As(err, &product):
		writeProblems(w, product, problems.FieldProblems())
	case errors.As(err, &product):
		code, ok := statusOf[product.Code()]
		if !ok {
			code, ok = messages.WorkspaceHTTPStatus[product.Code()]
		}
		if !ok {
			code, ok = messages.AppInferenceHTTPStatus[product.Code()]
		}
		var console interface{ StatusCode() int }
		if errors.As(err, &console) {
			code, ok = console.StatusCode(), true
		}
		if !ok {
			code = http.StatusConflict
		}
		w.Header().Set("Cache-Control", "no-store")
		messages.WriteHTTPError(w, code, product)
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusServiceUnavailable, messages.ErrorServiceUnavailable, "the request did not finish", nil)
	default:
		h.log.Warn("app platform call failed", "err", err)
		writeError(w, http.StatusInternalServerError, messages.ErrorInternal, "internal error", nil)
	}
}

func writeError(w http.ResponseWriter, status int, code, message string, params map[string]any) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	messages.WriteHTTPError(w, status, messages.NewProductError(code, message, params))
}

func writeFieldInvalid(w http.ResponseWriter, field, detail string) {
	writeError(w, http.StatusBadRequest, messages.ErrorFieldInvalid, field+" "+detail, map[string]any{"field": field, "detail": detail})
}

// problemsBody is the management API's error shape with each field-level
// problem under "problems", as the console's routes answer invalid
// parameters.
type problemsBody struct {
	Error    string           `json:"error"`
	Code     string           `json:"code"`
	Params   map[string]any   `json:"params,omitempty"`
	Problems []dto.AppProblem `json:"problems"`
}

// writeProblems answers 422 with the problems.
func writeProblems(w http.ResponseWriter, product *messages.ProductError, problems []dto.AppProblem) {
	raw, _ := json.Marshal(problemsBody{Error: product.Error(), Code: product.Code(), Params: product.Params(), Problems: problems})
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusUnprocessableEntity)
	_, _ = w.Write(append(raw, '\n'))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		writeError(w, http.StatusInternalServerError, messages.ErrorInternal, "internal error", nil)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
