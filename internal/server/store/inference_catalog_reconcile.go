package store

import (
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"
)

// catalogBatchRows is how many catalog rows one statement reads or writes.
const catalogBatchRows = 100

// storedCatalogModels reads, by model ID, the rows of the catalog models that
// are stored already: their keys and creation times, which a reconcile keeps.
func storedCatalogModels(tx *gorm.DB, models []InferenceModel) (map[string]InferenceModel, error) {
	stored := make(map[string]InferenceModel, len(models))
	for chunk := range slices.Chunk(models, catalogBatchRows) {
		ids := make([]string, len(chunk))
		for i := range chunk {
			ids[i] = strings.ToLower(strings.TrimSpace(chunk[i].ModelID)) // as normalizeInferenceModel
		}
		var rows []InferenceModel
		if err := tx.Select("id", "model_id", "created_at").Where("model_id IN ?", ids).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			stored[row.ModelID] = row
		}
	}
	return stored, nil
}

// catalogKeep maps a model ID to the upstream spec names a reconcile leaves
// alone. A model the catalog does not carry at all is left alone whole.
type catalogKeep map[string]map[string]struct{}

func reconcileInferenceCatalog(tx *gorm.DB, models []InferenceModel, pruneUpstream bool, keep catalogKeep) error {
	seenModels := make(map[string]struct{}, len(models))
	stored, err := storedCatalogModels(tx, models)
	if err != nil {
		return err
	}
	for i := range models {
		model := &models[i]
		normalizeInferenceModel(model)
		specs := model.Specs
		// GORM otherwise auto-saves the association during Create/Save and
		// the explicit reconciliation below would insert it a second time.
		model.Specs = nil
		if model.ModelID == "" {
			return fmt.Errorf("catalog model %d requires model_id", i)
		}
		if _, duplicate := seenModels[model.ModelID]; duplicate {
			return fmt.Errorf("duplicate catalog model_id %q", model.ModelID)
		}
		seenModels[model.ModelID] = struct{}{}
		if model.Source == "" {
			model.Source = "upstream"
		}
		if model.Source == CommunitySpecSource {
			return ErrCommunityReadOnly
		}
		if model.Source != "upstream" && model.Source != "user" {
			return fmt.Errorf("catalog model %s has invalid source %q", model.ModelID, model.Source)
		}
		existing, found := stored[model.ModelID]
		if !found {
			model.ID = 0
			if err := tx.Create(model).Error; err != nil {
				return err
			}
		} else {
			model.ID, model.CreatedAt = existing.ID, existing.CreatedAt
			// An explicit column list, so a field added to the entity is not
			// written here until it is named. That is the point - a reconcile
			// must not clobber columns it does not own - but it also means a
			// new catalog field reaches fresh databases (which Create fills
			// wholesale) and silently skips every existing row.
			if err := tx.Model(&existing).Select("display_title", "parameter_count", "architecture", "input_modalities", "model_config", "kv_bytes_per_token", "readme_zh_cn", "readme_en", "package_digest", "context_length", "release_date", "source", "unsupported", "updated_at").Updates(model).Error; err != nil {
				return err
			}
		}
		var storedSpecs []InferenceSpecRow
		if err := tx.Select("id", "source", "name", "created_at").Where("model_id = ?", model.ID).Find(&storedSpecs).Error; err != nil {
			return err
		}
		specByIdentity := make(map[string]InferenceSpecRow, len(storedSpecs))
		for _, row := range storedSpecs {
			specByIdentity[row.Source+"\x00"+row.Name] = row
		}
		var added []*InferenceSpecRow
		seenSpecs := make(map[string]struct{}, len(specs))
		targetSource := "user"
		if pruneUpstream {
			targetSource = "upstream"
		}
		seenTargetSpecs := make(map[string]struct{})
		for j := range specs {
			spec := &specs[j]
			if strings.TrimSpace(spec.Source) == "" {
				spec.Source = model.Source
			}
			if strings.TrimSpace(spec.PackageDigest) == "" {
				spec.PackageDigest = model.PackageDigest
			}
			normalizeInferenceSpec(spec)
			spec.ModelID = model.ID
			if spec.Name == "" || spec.Engine == "" || spec.Image == "" || spec.Quantization == "" {
				return fmt.Errorf("model %s spec %d requires name, engine, image, and quantization", model.ModelID, j)
			}
			if spec.Source == CommunitySpecSource {
				return ErrCommunityReadOnly
			}
			if spec.Source != "upstream" && spec.Source != "user" {
				return fmt.Errorf("model %s spec %s has invalid source %q", model.ModelID, spec.Name, spec.Source)
			}
			identity := spec.Source + "\x00" + spec.Name
			if _, duplicate := seenSpecs[identity]; duplicate {
				return fmt.Errorf("model %s has duplicate %s spec name %q", model.ModelID, spec.Source, spec.Name)
			}
			seenSpecs[identity] = struct{}{}
			if spec.Source == targetSource {
				seenTargetSpecs[spec.Name] = struct{}{}
			}
			if err := validateCatalogJSON(spec); err != nil {
				return fmt.Errorf("model %s spec %s: %w", model.ModelID, spec.Name, err)
			}
			existingSpec, found := specByIdentity[identity]
			if !found {
				spec.ID = 0
				added = append(added, spec)
				continue
			}
			spec.ID, spec.CreatedAt = existingSpec.ID, existingSpec.CreatedAt
			if err := tx.Save(spec).Error; err != nil {
				return err
			}
		}
		if len(added) > 0 {
			if err := tx.CreateInBatches(added, catalogBatchRows).Error; err != nil {
				return err
			}
		}
		// A catalog import is authoritative for this model's specs. Removing
		// omitted specs prevents old five-layer configurations resurfacing.
		if pruneUpstream {
			for name := range keep[model.ModelID] {
				seenTargetSpecs[name] = struct{}{}
			}
		}
		if len(storedSpecs) == 0 {
			continue // nothing was there to remove
		}
		query := tx.Where("model_id = ? AND source = ?", model.ID, targetSource)
		if len(seenTargetSpecs) > 0 {
			query = query.Where("name NOT IN ?", mapKeys(seenTargetSpecs))
		}
		if err := query.Delete(&InferenceSpecRow{}).Error; err != nil {
			return err
		}
	}
	if pruneUpstream {
		// Upstream imports are authoritative, while user-owned rows are kept
		// for the editor. Remove upstream models omitted by the latest import
		// together with their specs so stale executable configs cannot resurface.
		for modelID := range keep {
			seenModels[modelID] = struct{}{}
		}
		modelKeys := mapKeys(seenModels)
		var stale []InferenceModel
		if err := tx.Where("source = ? AND model_id NOT IN ?", "upstream", modelKeys).Find(&stale).Error; err != nil {
			return err
		}
		for _, item := range stale {
			if err := tx.Where("model_id = ? AND source = ?", item.ID, "upstream").Delete(&InferenceSpecRow{}).Error; err != nil {
				return err
			}
		}
		// Resolve references after removing all obsolete executable specs.
		// Otherwise the order of stale rows could change which models survive.
		if len(stale) == 0 {
			return nil
		}
		references, err := catalogComponentReferences(tx, 0)
		if err != nil {
			return err
		}
		for _, item := range stale {
			var remaining int64
			if err := tx.Model(&InferenceSpecRow{}).Where("model_id = ?", item.ID).Count(&remaining).Error; err != nil {
				return err
			}
			if _, mounted := references[item.ModelID]; remaining == 0 && !mounted {
				if err := tx.Delete(&InferenceModel{}, item.ID).Error; err != nil {
					return err
				}
				continue
			}
			// Keep the shared parent, without the obsolete upstream package.
			source := "user"
			if remaining > 0 {
				var local int64
				if err := tx.Model(&InferenceSpecRow{}).Where("model_id = ? AND source = ?", item.ID, "user").Count(&local).Error; err != nil {
					return err
				}
				if local == 0 {
					source = CommunitySpecSource
				}
			}
			if err := tx.Model(&InferenceModel{}).Where("id = ?", item.ID).
				Select("source", "package_digest", "readme_zh_cn", "readme_en").Updates(InferenceModel{Source: source}).Error; err != nil {
				return err
			}
		}
	}
	return nil
}
