package pluginhost

import (
	"net/http"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

func (h *hostConn) checkMaintenanceReady(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || h.maintenanceReady == nil {
		writeWire(w, methodNotServed(r))
		return
	}
	owner, refusal := h.waitOwner(r.Context())
	if refusal != nil {
		writeWire(w, refusal)
		return
	}
	if owner.Use[extapi.CapMaintenance] < 1 {
		writeWire(w, Refuse(extapi.ReasonFailedPrecondition, messages.ErrorPluginCapabilityNotOffered,
			"the plugin did not negotiate maintenance", map[string]any{"id": owner.ID, "capability": extapi.CapMaintenance, "version": 1}))
		return
	}
	ready, err := h.maintenanceReady(owner.ID)
	if err != nil {
		h.log.Error("reading the plugin upgrade marker", "plugin", owner.ID, "err", err)
		writeWire(w, Refuse(extapi.ReasonInternal, messages.ErrorPluginHostFailed, "maintenance state unavailable", nil))
		return
	}
	writeJSON(w, http.StatusOK, extapi.MaintenanceReadiness{Ready: ready})
}
