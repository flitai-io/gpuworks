package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
)

// The task center (docs/how-to/task-center.md, ADR 0148): every task in
// one list, read from each owner's rows, and what runs on a node. Package
// tasks does the work; this file decodes, calls and maps errors.

// TasksService is the task center as the management API sees it.
type TasksService interface {
	List(ctx context.Context, userID uint, admin bool, req dto.TaskListRequest) (dto.TaskPage, error)
	NodeOccupants(ctx context.Context, userID uint, admin bool, nodeUUID string) (dto.NodeOccupants, error)
}

// AppJobRunLister is the cluster-wide list of job runs, beside the apps
// service's job runs.
type AppJobRunLister interface {
	ListJobRuns(ctx context.Context, req dto.AppJobRunListRequest) (dto.AppJobRunPage, error)
}

// AppJobRunCounter counts the job runs that have not ended for the
// dashboard: Active running or stopping, Waiting pending or pulling.
type AppJobRunCounter interface {
	CountActiveJobRuns() (active, waiting int, err error)
}

var errTasksUnavailable = errors.New("the task center is not available on this server")

// taskListValues is a repeatable, comma-separated query parameter, each value
// once, blanks dropped.
func taskListValues(q url.Values, name string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range q[name] {
		for _, v := range strings.Split(raw, ",") {
			if v = strings.TrimSpace(v); v != "" && !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	return out
}

// writeTaskErr maps the task center's and the job runs list's errors.
func writeTaskErr(w http.ResponseWriter, err error) {
	var filter interface{ ListFilter() (string, string) }
	var notFound interface{ NotFound() bool }
	var forbidden interface{ Forbidden() bool }
	switch {
	case errors.As(err, &filter):
		name, value := filter.ListFilter()
		writeErr(w, http.StatusBadRequest, listFilterError(name, value))
	case errors.As(err, &forbidden) && forbidden.Forbidden():
		writeProductError(w, http.StatusForbidden, ErrorAdministratorRequired, "administrator role required", nil)
	case errors.As(err, &notFound) && notFound.NotFound():
		writeErr(w, http.StatusNotFound, err)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}

// listTasks serves GET /api/v1/tasks: category (submitted, the default, or
// system: administrators only), kind and phase (repeatable or
// comma-separated), node (a UUID), q, since (RFC 3339; ended tasks created
// since then, seven days back by default), limit (1-100, default 50) and
// cursor (a page's next).
func (a *apiHandlers) listTasks(w http.ResponseWriter, r *http.Request) {
	if a.d.Tasks == nil {
		writeErr(w, http.StatusServiceUnavailable, errTasksUnavailable)
		return
	}
	q := r.URL.Query()
	req := dto.TaskListRequest{
		Category: strings.TrimSpace(q.Get("category")),
		Kinds:    taskListValues(q, "kind"),
		Phases:   taskListValues(q, "phase"),
		NodeUUID: strings.TrimSpace(q.Get("node")),
		Query:    strings.TrimSpace(q.Get("q")),
		Group:    strings.TrimSpace(q.Get("group")),
		Cursor:   strings.TrimSpace(q.Get("cursor")),
	}
	if raw := strings.TrimSpace(q.Get("since")); raw != "" {
		since, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeFieldInvalid(w, "since", "must be an RFC 3339 time")
			return
		}
		req.Since = &since
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			writeFieldInvalid(w, "limit", "must be an integer from 1 to 100")
			return
		}
		req.Limit = n
	}
	claims, _ := a.claimsFromRequest(r)
	page, err := a.d.Tasks.List(r.Context(), claims.UserID, claims.May(auth.ActionAppsRead), req)
	if err != nil {
		writeTaskErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// nodeOccupants serves GET /api/v1/nodes/{uuid}/occupants: the inference
// instances on the node, and for an administrator its app instances and
// the job runs that hold its cards.
func (a *apiHandlers) nodeOccupants(w http.ResponseWriter, r *http.Request) {
	if a.d.Tasks == nil {
		writeErr(w, http.StatusServiceUnavailable, errTasksUnavailable)
		return
	}
	claims, _ := a.claimsFromRequest(r)
	out, err := a.d.Tasks.NodeOccupants(r.Context(), claims.UserID, claims.May(auth.ActionAppsRead), chi.URLParam(r, "uuid"))
	if err != nil {
		writeTaskErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// listAllAppJobRuns serves GET /api/v1/app-job-runs: the cluster's job
// runs newest first, filtered by app, instance, job, state (each
// repeatable or comma-separated), node (a UUID) and group; limit (1-200,
// default 50) and cursor (a page's next). Administrators only.
func (a *apiHandlers) listAllAppJobRuns(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	if a.d.Apps == nil {
		writeProductError(w, http.StatusServiceUnavailable, ErrorAppsNotConfigured, "job runs are not available on this server", nil)
		return
	}
	q := r.URL.Query()
	req := dto.AppJobRunListRequest{
		Apps: taskListValues(q, "app"), Instances: taskListValues(q, "instance"), Jobs: taskListValues(q, "job"),
		States: taskListValues(q, "state"), Node: strings.TrimSpace(q.Get("node")), Group: strings.TrimSpace(q.Get("group")),
		Cursor: strings.TrimSpace(q.Get("cursor")),
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			writeFieldInvalid(w, "limit", "must be an integer from 1 to 200")
			return
		}
		req.Limit = n
	}
	full, ok := includeResult(w, q.Get("include"))
	if !ok {
		return
	}
	req.FullResults = full
	page, err := a.d.Apps.ListJobRuns(r.Context(), req)
	if err != nil {
		var filter interface{ ListFilter() (string, string) }
		if errors.As(err, &filter) {
			writeTaskErr(w, err)
			return
		}
		writeAppJobErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// taskRoutes registers the task center's routes (ADR 0148): the list of
// tasks and a node's occupants, fleet reads whose rows a member sees only
// when the owners let them.
func (a *apiHandlers) taskRoutes(r chi.Router) {
	r.Get("/nodes/{uuid}/occupants", a.nodeOccupants)
	r.Get("/tasks", a.listTasks)
}
