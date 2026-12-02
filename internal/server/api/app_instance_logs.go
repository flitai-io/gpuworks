package api

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// AppInstanceLogsService finds the node an instance's container is on, for
// its logs. The apps service implements it beside AppsService; a server
// whose apps do not is answered 503.
type AppInstanceLogsService interface {
	NodeUUID(ctx context.Context, id string) (string, error)
}

// appInstanceLogs streams the logs of an instance's container over SSE,
// the way a job run's are (appJobRunLogs): the last 200 lines, then what
// follows until the container exits. A failed container is kept on its node
// until the next attempt, a restart, a stop or the instance's deletion
// replaces or removes it, so the logs of a failed start can be read. No
// container on the node is 404 APP_INSTANCE_LOGS_NONE, a node that cannot
// read them 503 APP_INSTANCE_LOGS_UNAVAILABLE.
func (a *apiHandlers) appInstanceLogs(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	logs, ok := a.d.Apps.(AppInstanceLogsService)
	if !ok {
		writeProductError(w, http.StatusServiceUnavailable, ErrorAppsNotConfigured, "instance logs are not available on this server", nil)
		return
	}
	id := chi.URLParam(r, "id")
	nodeUUID, err := logs.NodeUUID(r.Context(), id)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	params := map[string]any{"id": id}
	a.streamAppLogs(w, r, nodeUUID, id, func(answer proto.AppLogsAnswer) {
		if answer.Code == proto.ErrorAppJobLogsNone {
			writeProductError(w, http.StatusNotFound, messages.ErrorAppInstanceLogsNone,
				"app instance "+id+" has no logs: its container does not exist on its node", params)
			return
		}
		writeProductError(w, http.StatusServiceUnavailable, messages.ErrorAppInstanceLogsUnavailable,
			"the node could not read the logs of app instance "+id+": "+answer.Message, params)
	})
}
