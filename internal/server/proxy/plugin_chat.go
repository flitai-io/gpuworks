package proxy

import (
	"net/http"

	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

// PluginChat serves a binding that the plugin host has already authorized.
// It rechecks the binding against the replica used to construct the target.
func (p *Proxy) PluginChat(w http.ResponseWriter, request *http.Request, binding extapi.HostModelBinding) {
	r := request.Clone(request.Context())
	r.URL.Path, r.URL.RawPath, r.URL.RawQuery = "/v1/chat/completions", "", ""
	r.Header = make(http.Header)
	r.Header.Set("Content-Type", "application/json")
	modelName, cleanup, err := extractModel(r, p.maxBodyBytes)
	defer cleanup()
	if err != nil {
		writeRefusal(w, r, requestRefusal(err))
		return
	}
	if modelName == "" {
		writeAPIError(w, r, ErrorModelRequired, nil)
		return
	}
	r.Header.Set(instanceHeader, binding.Instance)
	dep, tgt, _, rejection, asleep := p.resolvePinnedTarget(r, modelName, &binding)
	if rejection != nil {
		p.answerRefusal(w, r, deploymentIDOrZero(dep), rejection, asleep)
		return
	}
	if !inferenceapi.AllowsContractRequest(p.store.DeploymentContract(dep), r.Method, r.URL.Path) {
		writeAPIError(w, r, ErrorModelRouteNotExposed, map[string]any{"model": modelName, "method": r.Method, "path": r.URL.Path})
		return
	}
	r, ok := p.decidePriority(w, r)
	if ok {
		p.serveSelectedTarget(w, r, modelName, tgt, dep.ID)
	}
}
