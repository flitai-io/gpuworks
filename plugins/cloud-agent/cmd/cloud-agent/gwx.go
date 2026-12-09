package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"gpuworks.ai/cloud-agent/internal/adminroutes"
	"gpuworks.ai/gpuworks/pkg/extapi"
	"gpuworks.ai/gpuworks/pkg/pluginsdk"
)

func installedManifest() (*extapi.Manifest, extapi.Digest, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, "", err
	}
	path := filepath.Join(filepath.Dir(exe), "..", "..", "manifest.json")
	file, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer file.Close()
	const maxManifest = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(file, maxManifest+1))
	if err != nil {
		return nil, "", err
	}
	if len(raw) > maxManifest {
		return nil, "", errors.New("plugin manifest exceeds 4 MiB")
	}
	manifest, err := extapi.DecodeManifest(raw)
	return manifest, extapi.DigestOf(raw), err
}

// adminRoutes translates the host's /r namespace into the existing
// management API only after verifying the action signed by this instance.
func adminRoutes(id string, admin http.Handler) http.Handler {
	mux := http.NewServeMux()
	for _, route := range adminroutes.For(id) {
		mux.Handle(route.Method+" /r"+route.Pattern, pluginsdk.RequirePrincipal(route.Action, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			forward := r.Clone(r.Context())
			forward.URL.Path = "/v1/admin" + strings.TrimPrefix(r.URL.Path, "/r")
			forward.URL.RawPath = ""
			admin.ServeHTTP(w, forward)
		})))
	}
	return mux
}

func gwxServe(ctx context.Context, manifest *extapi.Manifest, digest extapi.Digest, handler http.Handler, init, start func(context.Context, *pluginsdk.Plugin) error) error {
	requires := map[string]extapi.Range{
		extapi.CapMaintenance:      {Min: 1, Max: 1},
		extapi.CapRoutes:           {Min: 1, Max: 1},
		extapi.CapHostModelCatalog: {Min: 1, Max: 1},
		extapi.CapHostChat:         {Min: 1, Max: 1},
	}
	for capability, supported := range requires {
		if manifest.Requires[capability] != supported.Min {
			return fmt.Errorf("invalid %s manifest: %s@%d required", manifest.ID, capability, supported.Min)
		}
	}
	return pluginsdk.Run(ctx, pluginsdk.Config{
		ID: manifest.ID, Version: manifest.Version, ManifestSHA256: digest,
		Requires: requires, Handler: handler, Init: init, Start: start,
		Uses: map[string]extapi.Range{extapi.CapAdminIframe: {Min: 1, Max: 1}},
	})
}
