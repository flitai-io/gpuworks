package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// exportTemplate builds a fresh, importable package. An installed package
// digest can cover many unrelated models, or be absent after a YAML import.
func (a *apiHandlers) exportTemplate(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	modelID := strings.TrimSpace(q.Get("model_id"))
	if modelID == "" {
		writeProductError(w, http.StatusBadRequest, messages.ErrorInferenceTemplateModelRequired, "model_id is required", nil)
		return
	}
	source, name := q.Get("spec_source"), q.Get("spec_name")
	archive, ok := a.exportTemplateArchive(w, modelID, source, name)
	if !ok {
		return
	}
	filename := modelID
	if name != "" {
		filename += "-" + source + "-" + name
	}
	filename = strings.NewReplacer("/", "-", "\\", "-").Replace(filename)
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename + ".gpuworks-catalog.tar.gz"}))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(archive)))
	_, _ = w.Write(archive)
}

func (a *apiHandlers) exportTemplateArchive(w http.ResponseWriter, modelID, source, name string) ([]byte, bool) {
	// Hold a consistent view of spec rows and their packages while collecting
	// files. A concurrent import may otherwise retire the old package.
	a.catalogWrite.Lock()
	defer a.catalogWrite.Unlock()
	row, err := a.d.Store.InferenceModelByModelID(modelID)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, store.ErrNotFound) {
			status = http.StatusNotFound
		}
		writeErr(w, status, err)
		return nil, false
	}
	if !selectPortableSpecs(w, row, source, name) {
		return nil, false
	}
	archive, err := a.buildTemplateArchive(row)
	if err != nil {
		writeErr(w, http.StatusBadRequest, catalogInvalid(err))
		return nil, false
	}
	return archive, true
}

// Both cloning and exporting flatten the source dimension. Never pick
// between an identically named built-in and user spec on the user's behalf.
func selectPortableSpecs(w http.ResponseWriter, row *store.InferenceModel, source, name string) bool {
	if (source != "" && source != "user" && source != "upstream") || (source == "") != (name == "") {
		writeProductError(w, http.StatusBadRequest, ErrorTemplateExportSelection, "choose a spec and its source together", nil)
		return false
	}
	if name != "" {
		i := slices.IndexFunc(row.Specs, func(s store.InferenceSpecRow) bool { return s.Source == source && s.Name == name })
		if i < 0 {
			writeErr(w, http.StatusNotFound, store.ErrInferenceSpecNotFound)
			return false
		}
		row.Specs = row.Specs[i : i+1]
	} else if duplicateSpecNames(row.Specs) {
		writeProductError(w, http.StatusConflict, ErrorTemplateExportSelection, "select one spec when built-in and user specs share a name", nil)
		return false
	}
	return true
}

func (a *apiHandlers) buildTemplateArchive(row *store.InferenceModel) ([]byte, error) {
	model, err := inferencecatalog.FromFlatStoreModel(*row)
	if err != nil {
		return nil, err
	}
	catalog, err := a.withComponentModels(inferencecatalog.FlatCatalog{Models: []inferencecatalog.InferenceModel{model}})
	if err != nil {
		return nil, err
	}
	files, err := a.inferenceTemplateFiles(*row, row.ModelID)
	if err != nil {
		return nil, err
	}
	return inferencecatalog.BuildPackageArchive(catalog, files)
}

// Installed identity includes source. The portable catalog instead requires a
// unique name within a model, so same-name variants must travel separately.
func duplicateSpecNames(specs []store.InferenceSpecRow) bool {
	seen := make(map[string]bool, len(specs))
	for _, spec := range specs {
		if seen[spec.Name] {
			return true
		}
		seen[spec.Name] = true
	}
	return false
}

func (a *apiHandlers) exportInferenceTemplatePackage(w http.ResponseWriter, r *http.Request) {
	digest := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "digest")))
	decoded, err := hex.DecodeString(digest)
	if err != nil || len(decoded) != sha256.Size {
		writeProductError(w, http.StatusBadRequest, ErrorCatalogPackageDigestInvalid, "invalid catalog package digest", nil)
		return
	}

	var archive bytes.Buffer
	if a.d.CatalogPackages == nil {
		err = errors.New("catalog package storage is unavailable")
	} else {
		err = a.d.CatalogPackages.Pack(digest, &archive)
	}
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="gpuworks-catalog-%s.gpuworks-catalog.tar.gz"`, digest[:12]))
	w.Header().Set("ETag", `"`+digest+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(archive.Len()))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(archive.Bytes())
}
