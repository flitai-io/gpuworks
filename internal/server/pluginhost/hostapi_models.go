package pluginhost

import (
	"net/http"
	"slices"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

// ModelHost serves catalog and chat requests for the installed package
// identified by the authenticated connection.
type ModelHost interface {
	ServePluginModel(w http.ResponseWriter, r *http.Request, packageID string)
}

func (h *hostConn) modelCall(w http.ResponseWriter, r *http.Request, method, permission, capability string) {
	if r.Method != method || h.models == nil {
		writeWire(w, methodNotServed(r))
		return
	}
	owner, refusal := h.waitOwner(r.Context())
	switch {
	case refusal != nil:
	case !slices.Contains(owner.Grant.PermissionsGranted, permission):
		refusal = Refuse(extapi.ReasonPermissionDenied, messages.ErrorPluginHostNotPermitted,
			"the plugin was not granted "+permission, map[string]any{"id": owner.ID, "permission": permission})
	case owner.Use[capability] < 1:
		refusal = Refuse(extapi.ReasonFailedPrecondition, messages.ErrorPluginCapabilityNotOffered,
			"the plugin did not negotiate "+capability, map[string]any{"id": owner.ID, "capability": capability, "version": 1})
	}
	if refusal != nil {
		writeWire(w, refusal)
		return
	}
	h.models.ServePluginModel(w, r, owner.ID)
}
