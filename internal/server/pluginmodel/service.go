// Package pluginmodel authorizes plugin model calls against the site's
// deployment allowlist before they reach the inference gateway.
package pluginmodel

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/pkg/extapi"
)

type Service struct {
	Allow   map[string][]uint
	Catalog func(deploymentID uint) []extapi.HostModel
	Chat    func(http.ResponseWriter, *http.Request, extapi.HostModelBinding)
	Locked  func() bool
	Log     *slog.Logger
}

func (s Service) ServePluginModel(w http.ResponseWriter, r *http.Request, plugin string) {
	allowed := s.Allow[plugin]
	if r.URL.Path == extapi.PathHostModels {
		models := []extapi.HostModel{}
		for _, id := range allowed {
			models = append(models, s.Catalog(id)...)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(extapi.HostModels{Models: models})
		return
	}
	raw := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, extapi.PathHostDeployment), extapi.HostChatSuffix)
	id, err := strconv.ParseUint(raw, 10, strconv.IntSize)
	if err != nil || id == 0 || strconv.FormatUint(id, 10) != raw {
		http.Error(w, "invalid deployment id", http.StatusBadRequest)
		return
	}
	if !slices.Contains(allowed, uint(id)) || s.Locked() {
		http.Error(w, "inference not permitted", http.StatusForbidden)
		return
	}
	epoch := r.Header.Get(extapi.HeaderInstanceEpoch)
	instance := r.Header.Get(extapi.HeaderHostInstance)
	if len(epoch) != 64 || len(instance) == 0 || len(instance) > 64 || strings.TrimSpace(instance) != instance {
		http.Error(w, "instance and instance epoch required", http.StatusBadRequest)
		return
	}
	s.Log.Debug("plugin inference", "plugin", plugin, "deployment", id, "instance", instance)
	s.Chat(w, r, extapi.HostModelBinding{Instance: instance, DeploymentID: uint(id), Epoch: epoch})
}
