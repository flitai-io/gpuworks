package pluginsdk

import (
	"context"
	"encoding/json"
	"net/http"

	"gpuworks.ai/gpuworks/pkg/extapi"
)

// MaintenanceReady reports whether the host activated this version. While
// an upgrade's health gate runs, the process is available for probes and
// must leave admission closed.
func (p *Plugin) MaintenanceReady(ctx context.Context) (bool, error) {
	raw, err := p.hostAPI(ctx, extapi.CapMaintenance, http.MethodGet, extapi.PathHostMaintenanceReady, nil)
	if err != nil {
		return false, err
	}
	var result extapi.MaintenanceReadiness
	err = json.Unmarshal(raw, &result)
	return result.Ready, err
}
