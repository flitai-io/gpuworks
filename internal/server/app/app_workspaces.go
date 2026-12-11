package app

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/auth"
)

// Workspaces as the app wires them (ADR 0150): the API's port tickets and
// tunnels go to the entry, the cards' telemetry comes from the metrics
// store, and an account-bound entry ticket asks the store for its account.

// WorkspacePortTicket signs the console's one-time URL opening an http
// port of a workspace.
func (x appsAPI) WorkspacePortTicket(ctx context.Context, id, port, consoleOrigin, sessionHash string, userID uint) (dto.AppWorkspacePortOpen, error) {
	return x.entry.WorkspaceTicket(ctx, id, port, consoleOrigin, sessionHash, userID)
}

// ServeWorkspaceTunnel carries a tcp port of a workspace for an
// administrator.
func (x appsAPI) ServeWorkspaceTunnel(w http.ResponseWriter, r *http.Request, user auth.Claims, id, port string) error {
	return x.entry.ServeWorkspaceTunnel(w, r, "", id, port, "user:"+user.Username)
}

// AccountUser answers for an account by ID.
func (s storeSessions) AccountUser(id uint) (appentry.User, bool) {
	u, err := s.st.UserByID(id)
	if err != nil || u == nil {
		return appentry.User{}, false
	}
	return appentry.User{ID: u.ID, Username: u.Username, Role: appEntryRole(u.Role, uint(u.TenantID))}, true
}

// gpuSamplesWindow is how old a card's sample may be to count as latest.
const gpuSamplesWindow = 2 * time.Minute

// gpuSamplesFrom reads a card's latest utilization and memory in use from
// the metrics store (nil fields when there is no recent sample).
func gpuSamplesFrom(obs *observability) func(nodeUUID string, index int) approw.GPUSample {
	if obs == nil {
		return nil
	}
	return func(nodeUUID string, index int) approw.GPUSample {
		var out approw.GPUSample
		since := time.Now().Add(-gpuSamplesWindow).UnixMilli()
		match := map[string]string{"node": nodeUUID, "gpu": strconv.Itoa(index)}
		read := func(metric string) (float64, time.Time, bool) {
			points, err := obs.latestMetrics(metric, match, since)
			if err != nil {
				return 0, time.Time{}, false
			}
			for _, p := range points {
				if p.Labels["instance"] == "" {
					return p.Value, time.UnixMilli(p.TimeMS).UTC(), true
				}
			}
			return 0, time.Time{}, false
		}
		if v, at, ok := read("gpuworks_gpu_utilization"); ok {
			out.UtilizationPercent, out.At = &v, &at
		}
		if v, at, ok := read("gpuworks_gpu_memory_used_bytes"); ok {
			used := int64(v)
			out.MemoryUsedBytes = &used
			if out.At == nil {
				out.At = &at
			}
		}
		return out
	}
}
