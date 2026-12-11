package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/distribution"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// readNightlyCatalog reads the signed publication on demand without changing
// the installation's update channel. Import pins the digest shown by preview.
func (a *apiHandlers) readNightlyCatalog(w http.ResponseWriter, r *http.Request, expected string) (*distribution.TemplateCatalog, inferencecatalog.Archive, bool) {
	ctx, cancel := context.WithTimeout(r.Context(), updatesTimeout)
	defer cancel()
	var empty inferencecatalog.Archive
	fetched, ok := a.fetchChannelIndex(ctx, w, distribution.ChannelNightly)
	if !ok {
		return nil, empty, false
	}
	publication := fetched.Index.TemplateCatalog
	if publication == nil {
		writeNotPublished(w, "template_catalog")
		return nil, empty, false
	}
	if expected != "" && publication.PackageDigest != expected {
		writeProductError(w, http.StatusConflict, ErrorNightlyCatalogChanged, "the nightly catalog changed; reload it before importing", nil)
		return nil, empty, false
	}
	if publication.SchemaVersion > inferencecatalog.PackageSchemaVersion {
		writeProductError(w, http.StatusConflict, ErrorUpdateCatalogIncompatible, "the published inference template catalog needs a newer server",
			map[string]any{"schema_version": publication.SchemaVersion, "supported": inferencecatalog.PackageSchemaVersion})
		return nil, empty, false
	}
	raw, ok := a.channelFile(ctx, w, fetched, publication.File)
	if !ok {
		return nil, empty, false
	}
	archive, _, err := inferencecatalog.ReadPackageArchiveTolerant(bytes.NewReader(raw))
	if err != nil {
		writeOfficialCatalogRejected(w, err)
		return nil, empty, false
	}
	return publication, archive, true
}

func (a *apiHandlers) listNightlyTemplates(w http.ResponseWriter, r *http.Request) {
	publication, archive, ok := a.readNightlyCatalog(w, r, "")
	if !ok {
		return
	}
	items := []dto.NightlyTemplateSpec{}
	for _, model := range archive.Package.Catalog.Models {
		for _, spec := range model.Specs {
			items = append(items, dto.NightlyTemplateSpec{
				ModelID: model.ModelID, SpecName: spec.Name, Engine: spec.Engine,
				DisplayNameZHCN: spec.DisplayNameZHCN, DisplayNameEN: spec.DisplayNameEN,
			})
		}
	}
	writeJSON(w, http.StatusOK, dto.NightlyTemplates{
		List: dto.NewList(items), CanImport: canRequest(r, auth.ActionTemplatesManage), Version: publication.Version, PackageDigest: publication.PackageDigest,
	})
}

func (a *apiHandlers) importNightlyTemplate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ModelID       string `json:"model_id"`
		SpecName      string `json:"spec_name"`
		PackageDigest string `json:"package_digest"`
		Overwrite     bool   `json:"overwrite"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	digest, err := hex.DecodeString(req.PackageDigest)
	if err != nil || len(digest) != sha256.Size || req.ModelID == "" || req.SpecName == "" {
		writeProductError(w, http.StatusBadRequest, ErrorNightlySelectionRequired, "select a model and spec from a nightly catalog", nil)
		return
	}
	publication, archive, ok := a.readNightlyCatalog(w, r, req.PackageDigest)
	if !ok {
		return
	}
	catalog, tree, err := archive.SelectSpec(req.ModelID, req.SpecName)
	if errors.Is(err, fs.ErrNotExist) {
		writeProductError(w, http.StatusNotFound, ErrorNightlySpecUnavailable, "the selected nightly spec is unavailable", nil)
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, catalogInvalid(err))
		return
	}
	rows, err := a.importedStoreModels(catalog)
	if err != nil {
		writeErr(w, http.StatusBadRequest, catalogInvalid(err))
		return
	}
	a.catalogWrite.Lock()
	defer a.catalogWrite.Unlock()
	packageDigest, created, err := a.d.CatalogPackages.Put(tree)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	for i := range rows {
		rows[i].PackageDigest = packageDigest
	}
	if err := a.d.Store.ImportNightlyInferenceSpec(rows, req.Overwrite, publication.Version); err != nil {
		a.removeCatalogPackageOnFailure(packageDigest, created)
		if errors.Is(err, store.ErrInferenceCatalogConflict) {
			writeProductError(w, http.StatusConflict, ErrorNightlySpecConflict, "a user spec with this name already exists", nil)
		} else {
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	a.pruneUnreferencedCatalogPackages()
	writeJSON(w, http.StatusOK, dto.NightlyTemplateImported{TemplateID: rows[0].ID, SpecName: req.SpecName, Version: publication.Version})
}
