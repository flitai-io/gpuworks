package pluginbridge

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/pluginhost"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

// prepareMaintenance runs only for packages requiring the maintenance
// contract. Callers hold the package operation lock through the stop.
func (b *Bridge) prepareMaintenance(ctx context.Context, id string) error {
	entry, err := b.entry(id)
	if err != nil || entry.Verified == nil || !entry.Control.Enabled ||
		entry.Verified.Revoked != nil || entry.Verified.Manifest.Requires[extapi.CapMaintenance] == 0 {
		return nil
	}
	status, supervised := b.host.Status(id)
	if !supervised || status.State == pluginhost.StateStopped || status.State == pluginhost.StateFailed {
		return nil
	}
	timeout, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	request := &http.Request{Method: http.MethodPost, URL: &url.URL{Path: extapi.PathMaintenance}, Header: make(http.Header)}
	response, err := b.Call(timeout, id, request, pluginhost.Class{Admin: true})
	if err == nil {
		defer response.Body.Close()
		if response.StatusCode == http.StatusNoContent {
			return nil
		}
	}
	return messages.NewProductError(messages.ErrorPluginMaintenanceBlocked, "the plugin did not confirm safe maintenance", map[string]any{"id": id})
}
