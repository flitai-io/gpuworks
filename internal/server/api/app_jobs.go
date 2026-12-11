package api

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Job runs (docs/how-to/run-apps.md): one execution of an app's job against
// an instance's data, on idle cards it holds until it ends. Every route is
// for administrators; package apps does the work, and this file only
// decodes, calls and maps the product errors to statuses.

// AppJobsService is job runs as the management API sees them, in DTOs. The
// apps service implements it beside AppsService; a server whose apps do not
// is answered 503.
type AppJobsService interface {
	// JobOptionsForModels answers the form with the models chosen for the
	// job's model parameters, as the query writes them (model=PARAM:ID).
	JobOptionsForModels(ctx context.Context, instanceID, job string, models []string) (dto.AppJobOptions, error)
	// CreateJobRun starts a run for the signed-in account userID.
	CreateJobRun(ctx context.Context, instanceID string, req dto.AppJobRunCreateRequest, userID uint) (dto.AppJobRun, error)
	JobRuns(ctx context.Context, instanceID string, q dto.AppJobRunQuery) ([]dto.AppJobRun, error)
	JobRunGroup(ctx context.Context, instanceID, group string) (dto.AppJobRunGroup, error)
	CancelJobRunGroup(ctx context.Context, instanceID, group string) (dto.AppJobRunGroupCancel, error)
	NodeJobResults(ctx context.Context, nodeUUID string, limit int) (dto.AppNodeJobResults, error)
	JobRun(ctx context.Context, id string) (dto.AppJobRun, error)
	CancelJobRun(ctx context.Context, id string) (dto.AppJobRun, error)
	DeleteJobRun(ctx context.Context, id string) error
	JobRunNodeUUID(ctx context.Context, id string, rank int) (string, error)
}

// appJobErrorStatus is the HTTP status of each job run product error that
// is not a conflict with the platform's state.
var appJobErrorStatus = map[string]int{
	messages.ErrorAppJobNotFound:         http.StatusNotFound,
	messages.ErrorAppJobRunNotFound:      http.StatusNotFound,
	messages.ErrorAppJobRankNotFound:     http.StatusNotFound,
	messages.ErrorAppJobParamsInvalid:    http.StatusUnprocessableEntity,
	messages.ErrorAppJobGPUsInvalid:      http.StatusBadRequest,
	messages.ErrorAppJobRanksInvalid:     http.StatusBadRequest,
	messages.ErrorAppJobRankGPUsMismatch: http.StatusBadRequest,
	messages.ErrorAppJobGroupInvalid:     http.StatusBadRequest,
	messages.ErrorAppJobGroupNotFound:    http.StatusNotFound,
	messages.ErrorAppJobWaitInvalid:      http.StatusBadRequest,
	messages.ErrorAppJobModelNotFound:    http.StatusNotFound,
	messages.ErrorFieldInvalid:           http.StatusBadRequest,
	messages.ErrorNotFound:               http.StatusNotFound,
	// The network the ranks of a run over several nodes would share
	// cannot carry their collectives: a conflict with the platform's
	// state, as the deployments answer it.
	messages.ErrorComputeNetworkAcceleratorRequired: http.StatusConflict,
	messages.ErrorComputeNetworkNoCards:             http.StatusConflict,
	messages.ErrorComputeNetworkRuntime:             http.StatusConflict,
}

// fieldProblems is an error that lists field-level problems (the apps
// service's invalid parameters).
type fieldProblems interface {
	FieldProblems() []dto.AppProblem
}

// appJobs reports whether the apps service is there for job runs, and
// answers 503 when it is not. Callers call a.d.Apps' methods themselves, so
// each is judged on its own toward the agent sessions (deps_sessions.go).
func (a *apiHandlers) appJobs(w http.ResponseWriter) bool {
	if !a.appsReady(w) {
		return false
	}
	if a.d.Apps == nil {
		writeProductError(w, http.StatusServiceUnavailable, ErrorAppsNotConfigured, "job runs are not available on this server", nil)
		return false
	}
	return true
}

func writeAppJobErr(w http.ResponseWriter, err error) {
	var problems fieldProblems
	if errors.As(err, &problems) {
		writeErrWith(w, http.StatusUnprocessableEntity, err, map[string]any{"problems": problems.FieldProblems()})
		return
	}
	var product *messages.ProductError
	if errors.As(err, &product) {
		if status, ok := appJobErrorStatus[product.Code()]; ok {
			writeErr(w, status, err)
			return
		}
	}
	writeAppErr(w, err)
}

func (a *apiHandlers) appJobOptions(w http.ResponseWriter, r *http.Request) {
	ok := a.appJobs(w)
	if !ok {
		return
	}
	job := strings.TrimSpace(r.URL.Query().Get("job"))
	if job == "" {
		writeFieldInvalid(w, "job", "is required")
		return
	}
	out, err := a.d.Apps.JobOptionsForModels(r.Context(), chi.URLParam(r, "id"), job, r.URL.Query()["model"])
	if err != nil {
		writeAppJobErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *apiHandlers) createAppJobRun(w http.ResponseWriter, r *http.Request) {
	ok := a.appJobs(w)
	if !ok {
		return
	}
	var req dto.AppJobRunCreateRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Job) == "" {
		writeFieldInvalid(w, "job", "is required")
		return
	}
	claims, _ := a.claimsFromRequest(r)
	run, err := a.d.Apps.CreateJobRun(r.Context(), chi.URLParam(r, "id"), req, claims.UserID)
	if err != nil {
		writeAppJobErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, run)
}

// listAppJobRuns pages an instance's runs newest first: ?limit= (1-200,
// default 50), ?before=<run id> for the page after that run, ?group= for
// one run group and ?state= (repeated or comma-separated) for some states.
func (a *apiHandlers) listAppJobRuns(w http.ResponseWriter, r *http.Request) {
	ok := a.appJobs(w)
	if !ok {
		return
	}
	q, ok := jobRunQuery(w, r)
	if !ok {
		return
	}
	runs, err := a.d.Apps.JobRuns(r.Context(), chi.URLParam(r, "id"), q)
	if err != nil {
		writeAppJobErr(w, err)
		return
	}
	if runs == nil {
		runs = []dto.AppJobRun{}
	}
	writeJSON(w, http.StatusOK, dto.CursorPage[dto.AppJobRun]{Items: runs})
}

func (a *apiHandlers) getAppJobRun(w http.ResponseWriter, r *http.Request) {
	ok := a.appJobs(w)
	if !ok {
		return
	}
	run, err := a.d.Apps.JobRun(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeAppJobErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (a *apiHandlers) cancelAppJobRun(w http.ResponseWriter, r *http.Request) {
	ok := a.appJobs(w)
	if !ok {
		return
	}
	run, err := a.d.Apps.CancelJobRun(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeAppJobErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (a *apiHandlers) deleteAppJobRun(w http.ResponseWriter, r *http.Request) {
	ok := a.appJobs(w)
	if !ok {
		return
	}
	if err := a.d.Apps.DeleteJobRun(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeAppJobErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// appJobRunLogs streams the container logs of one rank of a run over SSE
// (?rank=N, default 0: a single-node run's only rank, and the rank that
// prints the results of most collective tests), through the same logtail
// stream an instance's logs take (ref = the run ID) on that rank's node: the
// last 200 lines, then what follows until the container exits. The
// container, and with it the logs, is kept until the run is deleted.
func (a *apiHandlers) appJobRunLogs(w http.ResponseWriter, r *http.Request) {
	ok := a.appJobs(w)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	rank := 0
	if raw := r.URL.Query().Get("rank"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeFieldInvalid(w, "rank", "must be a whole number from 0")
			return
		}
		rank = n
	}
	nodeUUID, err := a.d.Apps.JobRunNodeUUID(r.Context(), id, rank)
	if err != nil {
		writeAppJobErr(w, err)
		return
	}
	params := map[string]any{"id": id, "rank": rank}
	a.streamAppLogs(w, r, nodeUUID, id, func(answer proto.AppLogsAnswer) {
		if answer.Code == proto.ErrorAppJobLogsNone {
			writeProductError(w, http.StatusNotFound, proto.ErrorAppJobLogsNone,
				fmt.Sprintf("rank %d of job run %s has no logs: its container does not exist on the node", rank, id), params)
			return
		}
		writeProductError(w, http.StatusServiceUnavailable, proto.ErrorAppJobLogsUnavailable,
			fmt.Sprintf("the node could not read the logs of rank %d of job run %s: %s", rank, id, answer.Message), params)
	})
}

// streamAppLogs streams over SSE the container logs of ref (an app
// instance ID or a job run ID) on node nodeUUID, through the node's logtail
// stream: the last 200 lines, then what follows until the container exits
// or the client hangs up. A node without the stream is 503; a node that
// answered with a code (no container, logs unreadable) is answered by
// refuse, before anything is streamed.
func (a *apiHandlers) streamAppLogs(w http.ResponseWriter, r *http.Request, nodeUUID, ref string, refuse func(proto.AppLogsAnswer)) {
	if a.d.NodeStreams == nil {
		writeErr(w, http.StatusServiceUnavailable, errNoLogtail)
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, errStreamingUnsupported)
		return
	}
	answer, conn, err := a.d.NodeStreams.OpenAppJobLogs(r.Context(), nodeUUID, ref)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	if answer.Code != "" {
		refuse(answer)
		return
	}
	defer conn.Close()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	stop := context.AfterFunc(r.Context(), func() { _ = conn.Close() })
	defer stop()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if err := writeSSELogLine(w, sc.Text()); err != nil {
			return
		}
		fl.Flush()
	}
}

// getAppJobRunGroup summarizes one run group of an instance.
func (a *apiHandlers) getAppJobRunGroup(w http.ResponseWriter, r *http.Request) {
	ok := a.appJobs(w)
	if !ok {
		return
	}
	out, err := a.d.Apps.JobRunGroup(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "group"))
	if err != nil {
		writeAppJobErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// cancelAppJobRunGroup asks every run of a group that has not ended to end.
func (a *apiHandlers) cancelAppJobRunGroup(w http.ResponseWriter, r *http.Request) {
	ok := a.appJobs(w)
	if !ok {
		return
	}
	out, err := a.d.Apps.CancelJobRunGroup(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "group"))
	if err != nil {
		writeAppJobErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// nodeJobResults is the node read model of job results: the latest checks
// about each card of the node, across apps (?limit=, 1-2000: how many of
// the newest checks are read; default 500).
func (a *apiHandlers) nodeJobResults(w http.ResponseWriter, r *http.Request) {
	ok := a.appJobs(w)
	if !ok {
		return
	}
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 2000 {
			writeFieldInvalid(w, "limit", "must be an integer from 1 to 2000")
			return
		}
		limit = n
	}
	out, err := a.d.Apps.NodeJobResults(r.Context(), chi.URLParam(r, "uuid"), limit)
	if err != nil {
		writeAppJobErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// appJobRoutes registers the job run routes; appRoutes calls it inside its
// administrators-only group.
func (a *apiHandlers) appJobRoutes(r chi.Router) {
	r.Get("/app-instances/{id}/job-run-groups/{group}", a.getAppJobRunGroup)
	r.Post("/app-instances/{id}/job-run-groups/{group}/cancel", a.cancelAppJobRunGroup)
	r.Get("/nodes/{uuid}/job-results", a.nodeJobResults)
	r.Get("/app-instances/{id}/job-options", a.appJobOptions)
	r.Get("/app-instances/{id}/job-runs", a.listAppJobRuns)
	r.Post("/app-instances/{id}/job-runs", a.createAppJobRun)
	r.Get("/app-job-runs", a.listAllAppJobRuns)
	r.Get("/app-job-runs/{id}", a.getAppJobRun)
	r.Post("/app-job-runs/{id}/cancel", a.cancelAppJobRun)
	r.Delete("/app-job-runs/{id}", a.deleteAppJobRun)
	r.Get("/app-job-runs/{id}/logs", a.appJobRunLogs) // SSE
}

// jobRunStates are the run states a listing filters on.
var jobRunStates = []string{proto.AppJobWaiting, proto.AppJobPending, proto.AppJobPulling, proto.AppJobRunning, proto.AppJobCanceling,
	proto.AppJobSucceeded, proto.AppJobFailed, proto.AppJobCanceled}

// jobRunQuery reads a listing's query: limit (1-200), before, group and
// state (repeated or comma-separated, each a run state).
func jobRunQuery(w http.ResponseWriter, r *http.Request) (dto.AppJobRunQuery, bool) {
	query := r.URL.Query()
	q := dto.AppJobRunQuery{Before: query.Get("before"), Group: query.Get("group")}
	full, ok := includeResult(w, query.Get("include"))
	if !ok {
		return q, false
	}
	q.FullResults = full
	if raw := query.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			writeFieldInvalid(w, "limit", "must be an integer from 1 to 200")
			return q, false
		}
		q.Limit = n
	}
	for _, raw := range query["state"] {
		for _, state := range strings.Split(raw, ",") {
			state = strings.TrimSpace(state)
			if !slices.Contains(jobRunStates, state) {
				writeFieldInvalid(w, "state", "must be one of "+strings.Join(jobRunStates, ", "))
				return q, false
			}
			q.States = append(q.States, state)
		}
	}
	return q, true
}

// includeResult reads a listing's include: "result" asks for every run's
// result files whole (the page is then at most 50 runs), "" for the
// summaries; anything else is refused.
func includeResult(w http.ResponseWriter, raw string) (bool, bool) {
	switch raw {
	case "":
		return false, true
	case "result":
		return true, true
	}
	writeFieldInvalid(w, "include", "must be result")
	return false, false
}
