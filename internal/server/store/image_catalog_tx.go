package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/imagecatalog/pullref"
)

func upsertImageSeriesTx(tx *gorm.DB, series *ImageSeries) (*ImageSeries, bool, error) {
	series.Name = strings.TrimSpace(series.Name)
	if series.Name == "" {
		return nil, false, errors.New("series name is required")
	}
	if series.Purpose == "" {
		series.Purpose = ImagePurposeInference
	}
	if series.Purpose != ImagePurposeInference && series.Purpose != ImagePurposeEvaluation {
		return nil, false, errors.New("purpose must be inference or evaluation")
	}
	if series.Source == "" {
		series.Source = "community"
	}
	if series.Source != "official" && series.Source != "community" && series.Source != "custom" {
		return nil, false, errors.New("source must be official, community, or custom")
	}
	var existing ImageSeries
	err := tx.Where("name = ?", series.Name).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if err := tx.Create(series).Error; err != nil {
			return nil, false, err
		}
		return series, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	if existing.Source != "" && existing.Source != series.Source {
		return nil, false, fmt.Errorf("image series %q already belongs to source %q; cannot change it to %q", series.Name, existing.Source, series.Source)
	}
	if existing.Source != "official" {
		if emptyJSONList(series.CommonArgs) {
			series.CommonArgs = existing.CommonArgs
		}
		if emptyJSONList(series.CommonEnv) {
			series.CommonEnv = existing.CommonEnv
		}
	}
	series.ID = existing.ID
	columns := []any{"name", "engine", "purpose", "framework", "common_args", "common_env", "source", "notes", "enabled"}
	if existing.Source == "official" {
		columns = columns[:len(columns)-1]
	}
	if err := tx.Model(&existing).Select(columns[0], columns[1:]...).Updates(series).Error; err != nil {
		return nil, false, err
	}
	if err := tx.First(&existing, existing.ID).Error; err != nil {
		return nil, false, err
	}
	return &existing, false, nil
}

func upsertImageTx(tx *gorm.DB, img *Image, legacyCatalog bool) (*Image, bool, error) {
	img.ImageRef = strings.TrimSpace(img.ImageRef)
	if err := validateTaggedImageRef(img.ImageRef); err != nil {
		return nil, false, err
	}
	if img.Source == "" {
		img.Source = "community"
	}
	if img.Source != "official" && img.Source != "community" && img.Source != "custom" {
		return nil, false, errors.New("source must be official, community, or custom")
	}
	if img.Source != "official" {
		img.RegistryDigest, img.VLLMOmni = "", nil
		img.DGPUSupported = nil
		img.MooncakeSupported = nil
		img.PDIPC = nil
		img.KVMemoryTier, img.KVDiskTier, img.KVNeedsHMAOff, img.KVDiskMinKernel = "", "", false, ""
	}
	var existingSource Image
	if err := tx.Select("source").Where("image_ref = ?", img.ImageRef).First(&existingSource).Error; err == nil && existingSource.Source != "" && existingSource.Source != img.Source {
		return nil, false, fmt.Errorf("image %q already belongs to source %q; cannot change it to %q", img.ImageRef, existingSource.Source, img.Source)
	}
	if img.SeriesID == 0 {
		name := strings.TrimSpace(img.Name)
		if img.SeriesName != "" {
			name = strings.TrimSpace(img.SeriesName)
		}
		if name == "" {
			name = deriveImageSeriesName(img.ImageRef)
		}
		if img.SeriesName == "" && (img.Source == "community" || img.Source == "custom") {
			var resolveErr error
			name, resolveErr = resolveImageSeriesName(tx, name, img.Framework)
			if resolveErr != nil {
				return nil, false, resolveErr
			}
		}
		purpose := img.Purpose
		if purpose == "" {
			purpose = ImagePurposeInference
		}
		series, _, err := upsertImageSeriesTx(tx, &ImageSeries{Name: name, Engine: img.Engine, Purpose: purpose, Framework: img.Framework, Source: img.Source, Enabled: true})
		if err != nil {
			return nil, false, err
		}
		img.SeriesID = series.ID
	}
	var existing Image
	err := tx.Where("image_ref = ?", img.ImageRef).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if err := tx.Create(img).Error; err != nil {
			return nil, false, err
		}
		return img, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	if existing.Source != "" && existing.Source != img.Source {
		return nil, false, fmt.Errorf("image %q already belongs to source %q; cannot change it to %q", img.ImageRef, existing.Source, img.Source)
	}
	img.ID = existing.ID
	columns := []any{"series_id", "name", "engine", "engine_version", "framework", "framework_version", "variant", "arch", "source", "deprecated", "deprecated_since", "size_bytes", "notes", "offline_blob_sha256", "registry_sources", "auto_select", "rolling_tag", "upstream_gone", "kv_memory_tier", "kv_disk_tier", "kv_needs_hma_off", "kv_disk_min_kernel", "registry_digest", "vllm_omni", "dgpu_supported", "mooncake_supported", "pd_ipc_supported", "enabled"}
	if existing.Source == "official" {
		columns = columns[:len(columns)-1]
		img.RegistrySources = preserveClusterArchiveSources(img.RegistrySources, existing.RegistrySources)
	}
	if !legacyCatalog || img.RollingTag || existing.RollingTag || img.Arch != existing.Arch {
		columns = append(columns, "download_bytes")
	}
	if err := tx.Model(&existing).Select(columns[0], columns[1:]...).Updates(img).Error; err != nil {
		return nil, false, err
	}
	if err := tx.First(&existing, existing.ID).Error; err != nil {
		return nil, false, err
	}
	return &existing, false, nil
}

func reconcileMissingOfficialImagesTx(tx *gorm.DB, s *Store, rec *auditTx, seen map[string]struct{}, since string) (deleted, deprecated int, err error) {
	var official []Image
	if err := tx.Select("id", "image_ref", "series_id", "deprecated", "deprecated_since", "auto_select", "registry_sources", "vllm_omni", "registry_digest").Where("source = ?", "official").Find(&official).Error; err != nil {
		return 0, 0, err
	}
	missing := make([]Image, 0, len(official))
	refs := make([]string, 0, len(official))
	for _, row := range official {
		if _, ok := seen[row.ImageRef]; ok {
			continue
		}
		missing = append(missing, row)
		refs = append(refs, row.ImageRef)
	}
	if len(missing) == 0 {
		return 0, 0, nil
	}
	counts, err := imageReferenceCounts(tx, refs)
	if err != nil {
		return 0, 0, err
	}
	held, err := imageVersionsPresentOnNodes(tx, missing)
	if err != nil {
		return 0, 0, err
	}
	var templateRefs []struct{ Image, Source string }
	if err := tx.Model(&InferenceSpecRow{}).Distinct("image", "source").Scan(&templateRefs).Error; err != nil {
		return 0, 0, err
	}
	upstreamPins := map[string]bool{}
	userPins := map[string]bool{}
	for _, spec := range templateRefs {
		key := pullref.RefKey(spec.Image)
		if spec.Source == "upstream" {
			upstreamPins[key] = true
		} else {
			userPins[key] = true
		}
	}
	var retained []uint
	var retainedRefs []string
	var deprecateIDs, deleteIDs, withdrawnEvidence []uint
	var deprecatedRefs, deletedRefs []string
	seriesIDs := map[uint]struct{}{}
	for _, row := range missing {
		if row.VLLMOmni != nil || row.RegistryDigest != "" {
			withdrawnEvidence = append(withdrawnEvidence, row.ID)
		}
		var mirrors []string
		if row.RegistrySources != "" {
			if err := json.Unmarshal([]byte(row.RegistrySources), &mirrors); err != nil {
				slog.Warn("skipping missing official image with invalid registry_sources", "image_id", row.ID, "error", err)
				continue
			}
		}
		key := pullref.RefKey(row.ImageRef)
		upstream, user := upstreamPins[key], userPins[key]
		for _, ref := range mirrors {
			if pullref.IsArchiveURL(ref) {
				continue
			}
			k := pullref.RefKey(ref)
			upstream = upstream || upstreamPins[k]
			user = user || userPins[k]
		}
		if upstream {
			if row.AutoSelect != "manual" {
				retained = append(retained, row.ID)
				retainedRefs = append(retainedRefs, row.ImageRef)
			}
			continue
		}
		if user || counts[row.ImageRef] > 0 || held[row.ID] {
			if row.Deprecated && row.DeprecatedSince != "" {
				continue
			}
			deprecateIDs = append(deprecateIDs, row.ID)
			deprecatedRefs = append(deprecatedRefs, row.ImageRef)
			continue
		}
		deleteIDs = append(deleteIDs, row.ID)
		deletedRefs = append(deletedRefs, row.ImageRef)
		seriesIDs[row.SeriesID] = struct{}{}
	}
	affectedSeries := make([]uint, 0, len(seriesIDs))
	for id := range seriesIDs {
		affectedSeries = append(affectedSeries, id)
	}
	sort.Slice(affectedSeries, func(i, j int) bool { return affectedSeries[i] < affectedSeries[j] })
	for start := 0; start < len(retained); start += imageReferenceBatch {
		if err := tx.Model(&Image{}).Where("id IN ?", retained[start:min(start+imageReferenceBatch, len(retained))]).Update("auto_select", "manual").Error; err != nil {
			return 0, 0, err
		}
	}
	for start := 0; start < len(deprecateIDs); start += imageReferenceBatch {
		batch := deprecateIDs[start:min(start+imageReferenceBatch, len(deprecateIDs))]
		if err := tx.Model(&Image{}).Where("id IN ?", batch).Updates(map[string]any{"deprecated": true, "deprecated_since": since}).Error; err != nil {
			return 0, 0, err
		}
	}
	for start := 0; start < len(deleteIDs); start += imageReferenceBatch {
		batch := deleteIDs[start:min(start+imageReferenceBatch, len(deleteIDs))]
		if err := tx.Where("image_version_id IN ?", batch).Delete(&ImageNode{}).Error; err != nil {
			return 0, 0, err
		}
		if err := tx.Where("id IN ?", batch).Delete(&Image{}).Error; err != nil {
			return 0, 0, err
		}
	}
	for start := 0; start < len(withdrawnEvidence); start += imageReferenceBatch {
		batch := withdrawnEvidence[start:min(start+imageReferenceBatch, len(withdrawnEvidence))]
		if err := tx.Model(&Image{}).Where("id IN ?", batch).Updates(map[string]any{"vllm_omni": nil, "registry_digest": ""}).Error; err != nil {
			return 0, 0, err
		}
	}
	var deletedSeries []string
	if len(affectedSeries) > 0 {
		empty := tx.Model(&ImageSeries{}).
			Where("source = ? AND id IN ?", "official", affectedSeries).
			Where("NOT EXISTS (SELECT 1 FROM image_versions WHERE image_versions.series_id = image_series.id)")
		if err := empty.Pluck("name", &deletedSeries).Error; err != nil {
			return 0, 0, err
		}
		if len(deletedSeries) > 0 {
			if err := tx.Where("source = ? AND name IN ?", "official", deletedSeries).Delete(&ImageSeries{}).Error; err != nil {
				return 0, 0, err
			}
		}
	}
	rec.afterCommit(func() {
		for _, ref := range deletedRefs {
			s.Bus.PublishChange("image", ref, "deleted")
		}
		for _, name := range deletedSeries {
			s.Bus.PublishChange("image", name, "series_deleted")
		}
		for _, ref := range append(deprecatedRefs, retainedRefs...) {
			s.Bus.PublishChange("image", ref, "updated")
		}
	})
	return len(deleteIDs), len(deprecateIDs), nil
}
