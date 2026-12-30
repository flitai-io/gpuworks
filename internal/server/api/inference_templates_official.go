package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// The official inference template catalog (ADR 0040): "check for updates"
// reads it from the distribution channel, an administrator can upload it, and
// both replace the upstream specs the way the embedded catalog does.

// syncInferenceTemplates is the inference template catalog's "check for
// updates": it applies the official catalog package the distribution channel
// publishes (ADR 0040). Any request body is ignored.
func (a *apiHandlers) syncInferenceTemplates(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), updatesTimeout)
	defer cancel()
	fetched, ok := a.channelIndex(ctx, w)
	if !ok {
		return
	}
	catalog := fetched.Index.TemplateCatalog
	if catalog == nil {
		writeNotPublished(w, "template_catalog")
		return
	}
	if catalog.SchemaVersion > inferencecatalog.PackageSchemaVersion {
		writeProductError(w, http.StatusConflict, ErrorUpdateCatalogIncompatible, "the published inference template catalog needs a newer server",
			map[string]any{"schema_version": catalog.SchemaVersion, "supported": inferencecatalog.PackageSchemaVersion})
		return
	}
	raw, ok := a.channelFile(ctx, w, fetched, catalog.File)
	if !ok {
		return
	}
	a.applyOfficialInferenceCatalog(w, r, raw)
}

// uploadOfficialInferenceCatalog applies an official catalog package an
// administrator uploads, for an installation that cannot reach the channel.
// It replaces the upstream catalog exactly as "check for updates" does; a
// user's own templates go through /inference-templates/import instead.
func (a *apiHandlers) uploadOfficialInferenceCatalog(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !a.serverSettings().AllowContainerHostAccess() {
		if blocked, spec := a.uploadedOfficialCatalogHostAccess(raw); blocked {
			writeProductError(w, http.StatusForbidden, messages.ErrorContainerHostAccessLockedByServerConfig,
				"uploaded official template catalog introduces container host access ("+spec+") while server.yaml sets allow_container_host_access to false; sync from the signed official channel, or set allow_container_host_access: true in server.yaml and restart the server",
				map[string]any{"config_key": "allow_container_host_access", "spec": spec})
			return
		}
	}
	a.applyOfficialInferenceCatalog(w, r, raw)
}

// uploadedOfficialCatalogHostAccess reports whether an unsigned uploaded
// catalog archive introduces any host-access docker args or env variables
// beyond what this server's trusted upstream catalog already holds for the
// same (model_id, spec.name). Signed channel syncs skip this check.
func (a *apiHandlers) uploadedOfficialCatalogHostAccess(raw []byte) (bool, string) {
	archive, _, err := inferencecatalog.ReadPackageArchiveTolerant(bytes.NewReader(raw))
	if err != nil {
		return false, ""
	}
	allowed := a.trustedUpstreamHostAccessKeys()
	for _, model := range archive.Package.Catalog.Models {
		for _, spec := range model.Specs {
			items := append(deploy.DockerArgHostAccess(spec.DockerArgs), deploy.EnvHostAccess(spec.Env)...)
			if len(items) == 0 {
				continue
			}
			specKey := model.ModelID + "/" + spec.Name
			known := allowed[specKey]
			for _, item := range items {
				if !known[item.Key()] {
					return true, specKey
				}
			}
		}
	}
	return false, ""
}

func (a *apiHandlers) trustedUpstreamHostAccessKeys() map[string]map[string]bool {
	out := map[string]map[string]bool{}
	models, err := a.d.Store.ListInferenceModels()
	if err != nil {
		return out
	}
	for _, model := range models {
		for _, spec := range model.Specs {
			if spec.Source != "upstream" {
				continue
			}
			var dockerArgs []string
			var env map[string]string
			_ = json.Unmarshal([]byte(spec.DockerArgs), &dockerArgs)
			_ = json.Unmarshal([]byte(spec.Env), &env)
			items := append(deploy.DockerArgHostAccess(dockerArgs), deploy.EnvHostAccess(env)...)
			if len(items) == 0 {
				continue
			}
			specKey := model.ModelID + "/" + spec.Name
			m := map[string]bool{}
			for _, item := range items {
				m[item.Key()] = true
			}
			out[specKey] = m
		}
	}
	return out
}

// applyOfficialInferenceCatalog replaces the upstream specs with a catalog
// package's and answers the request.
func (a *apiHandlers) applyOfficialInferenceCatalog(w http.ResponseWriter, r *http.Request, raw []byte) {
	applied, err := a.auditedTemplateLibrary(r).ApplyOfficial(raw)
	if errors.Is(err, inferencecatalog.ErrMarketEnvelope) {
		a.requireCommunityPreview(w, r, raw)
		return
	}
	if err != nil {
		if inferencecatalog.KindOf(err) == inferencecatalog.KindUnreadable {
			writeOfficialCatalogRejected(w, err)
		} else {
			writeTemplateLibraryErr(w, err)
		}
		return
	}
	skipped := make([]dto.OfficialInferenceCatalogSkipped, len(applied.Skipped))
	for index, item := range applied.Skipped {
		skipped[index] = dto.OfficialInferenceCatalogSkipped{ModelID: item.ModelID, Spec: item.Spec, Reason: item.Reason}
	}
	writeJSON(w, http.StatusOK, dto.OfficialInferenceCatalogResult{Models: applied.Models, PackageDigest: applied.PackageDigest, Version: applied.Version, Skipped: skipped})
}

// writeOfficialCatalogRejected reports an official package this server cannot
// read or validate. Templates are published against the newest server, so the
// usual cause is a field or rule this build predates; the parser's own error
// stays attached for the cases where it is not.
func writeOfficialCatalogRejected(w http.ResponseWriter, err error) {
	writeProductError(w, http.StatusBadRequest, ErrorOfficialCatalogNeedsNewerServer,
		"this inference template catalog requires the latest server: "+err.Error(),
		map[string]any{"error": err.Error()})
}
