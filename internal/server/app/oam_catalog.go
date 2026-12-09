package app

import (
	"errors"
	"fmt"
	"io/fs"

	fieldtemplates "gpuworks.ai/gpuworks/build"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/packages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// SyncFieldInferenceCatalog applies the upstream catalog and adds the field
// profiles shipped by this build. An operator may already have edited some of
// them; the user-spec import checks each identity in its write transaction.
func SyncFieldInferenceCatalog(st *store.Store, cache *packages.Store) error {
	if err := SyncInferenceCatalog(st); err != nil {
		return err
	}
	for _, dir := range []string{"kunlun-oam-qwen06/catalog", "kunlun-oam-flash-256k/catalog", "kunlun-oam-docker-vf/catalog"} {
		root, err := fs.Sub(fieldtemplates.OAM, "inference-templates/"+dir)
		if err != nil {
			return err
		}
		pkg, err := inferencecatalog.LoadPackage(root)
		if err != nil {
			return fmt.Errorf("load %s: %w", dir, err)
		}
		digest, err := inferencecatalog.PackageDigest(root)
		if err != nil {
			return err
		}
		if _, err = cache.PutLoaded(root, digest); err != nil {
			return err
		}
		models, err := inferencecatalog.ToFlatStoreModels(pkg.Catalog)
		if err != nil {
			return err
		}
		for _, model := range models {
			model.PackageDigest = digest
			for _, spec := range model.Specs {
				// The 48 GiB diagnostic profile remains available by explicit import.
				if dir == "kunlun-oam-docker-vf/catalog" && spec.Name != "bf16-vllm-kunlun-oam-docker-vf24-r2" {
					continue
				}
				candidate := model
				candidate.Specs = []store.InferenceSpecRow{spec}
				err := st.ImportUserInferenceCatalog([]store.InferenceModel{candidate}, false)
				if err != nil && !errors.Is(err, store.ErrInferenceCatalogConflict) {
					return fmt.Errorf("install %s/%s: %w", model.ModelID, spec.Name, err)
				}
			}
		}
	}
	return nil
}
