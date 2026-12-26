package store

import (
	"errors"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/imagecatalog/catalogmodel"
)

var errNilImageCatalogStore = errors.New("image catalog store is nil")

// ImageCatalogRepo adapts *Store's image catalog queries and writes to
// catalogmodel value projections without leaking GORM entities. When tx is
// set, every read and write runs inside that transaction and defers bus
// publication to rec.
type ImageCatalogRepo struct {
	st  *Store
	tx  *gorm.DB
	rec *auditTx
}

// ImageCatalogRepo returns the store-backed repository for imagecatalog.
// Calling methods on a repo created from a nil Store degrades gracefully for
// read-only candidate resolution.
func (s *Store) ImageCatalogRepo() *ImageCatalogRepo {
	if s == nil {
		return nil
	}
	return &ImageCatalogRepo{st: s}
}

func (r *ImageCatalogRepo) ListImages() ([]catalogmodel.Image, error) {
	if r == nil || r.st == nil {
		return nil, nil
	}
	rows, err := r.st.ListImages()
	if err != nil {
		return nil, err
	}
	out := make([]catalogmodel.Image, len(rows))
	for i := range rows {
		out[i] = imageToCatalogModel(&rows[i])
	}
	return out, nil
}

func (r *ImageCatalogRepo) GetImageSeries(id uint) (catalogmodel.ImageSeries, error) {
	if r == nil || r.st == nil {
		return catalogmodel.ImageSeries{}, catalogmodel.ErrNotFound
	}
	row, err := r.st.GetImageSeries(id)
	if err != nil {
		return catalogmodel.ImageSeries{}, mapCatalogStoreErr(err)
	}
	return imageSeriesToCatalogModel(row), nil
}

func (r *ImageCatalogRepo) ImageSeriesByName(name string) (catalogmodel.ImageSeries, error) {
	if r == nil || r.st == nil {
		return catalogmodel.ImageSeries{}, errNilImageCatalogStore
	}
	if r.tx != nil {
		var row ImageSeries
		err := r.tx.Where("name = ?", name).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return catalogmodel.ImageSeries{}, catalogmodel.ErrNotFound
		}
		if err != nil {
			return catalogmodel.ImageSeries{}, err
		}
		return imageSeriesToCatalogModel(&row), nil
	}
	row, err := r.st.ImageSeriesByName(name)
	if err != nil {
		return catalogmodel.ImageSeries{}, mapCatalogStoreErr(err)
	}
	return imageSeriesToCatalogModel(row), nil
}

func (r *ImageCatalogRepo) ImageByRef(ref string) (catalogmodel.Image, error) {
	if r == nil || r.st == nil {
		return catalogmodel.Image{}, errNilImageCatalogStore
	}
	if r.tx != nil {
		var row Image
		err := r.tx.Where("image_ref = ?", ref).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return catalogmodel.Image{}, catalogmodel.ErrNotFound
		}
		if err != nil {
			return catalogmodel.Image{}, err
		}
		return imageToCatalogModel(&row), nil
	}
	row, err := r.st.ImageByRef(ref)
	if err != nil {
		return catalogmodel.Image{}, mapCatalogStoreErr(err)
	}
	return imageToCatalogModel(row), nil
}

func (r *ImageCatalogRepo) UpsertImageSeries(in *catalogmodel.ImageSeries) error {
	if r == nil || r.st == nil {
		return errNilImageCatalogStore
	}
	series := &ImageSeries{
		Name:       in.Name,
		Engine:     in.Engine,
		Purpose:    in.Purpose,
		Framework:  in.Framework,
		CommonArgs: in.CommonArgs,
		CommonEnv:  in.CommonEnv,
		Source:     in.Source,
		Notes:      in.Notes,
		Enabled:    in.Enabled,
	}
	if r.tx != nil {
		saved, created, err := upsertImageSeriesTx(r.tx, series)
		if err != nil {
			return mapCatalogStoreErr(err)
		}
		name, reason := saved.Name, "series_updated"
		if created {
			reason = "series_created"
		}
		r.rec.afterCommit(func() { r.st.Bus.PublishChange("image", name, reason) })
		return nil
	}
	_, err := r.st.UpsertImageSeries(series)
	return mapCatalogStoreErr(err)
}

func (r *ImageCatalogRepo) UpsertImage(in *catalogmodel.Image) error {
	if r == nil || r.st == nil {
		return errNilImageCatalogStore
	}
	if r.tx != nil {
		saved, created, err := upsertImageTx(r.tx, imageFromCatalogModel(in), false)
		if err != nil {
			return mapCatalogStoreErr(err)
		}
		ref, reason := saved.ImageRef, "updated"
		if created {
			reason = "created"
		}
		r.rec.afterCommit(func() { r.st.Bus.PublishChange("image", ref, reason) })
		return nil
	}
	_, err := r.st.UpsertImage(imageFromCatalogModel(in))
	return mapCatalogStoreErr(err)
}

func (r *ImageCatalogRepo) UpsertLegacyCatalogImage(in *catalogmodel.Image) error {
	if r == nil || r.st == nil {
		return errNilImageCatalogStore
	}
	if r.tx != nil {
		saved, created, err := upsertImageTx(r.tx, imageFromCatalogModel(in), true)
		if err != nil {
			return mapCatalogStoreErr(err)
		}
		ref, reason := saved.ImageRef, "updated"
		if created {
			reason = "created"
		}
		r.rec.afterCommit(func() { r.st.Bus.PublishChange("image", ref, reason) })
		return nil
	}
	_, err := r.st.UpsertLegacyCatalogImage(imageFromCatalogModel(in))
	return mapCatalogStoreErr(err)
}

func imageFromCatalogModel(in *catalogmodel.Image) *Image {
	return &Image{
		SeriesID:          in.SeriesID,
		Name:              in.Name,
		Purpose:           in.Purpose,
		Engine:            in.Engine,
		EngineVersion:     in.EngineVersion,
		Framework:         in.Framework,
		FrameworkVersion:  in.FrameworkVersion,
		Arch:              in.Arch,
		ImageRef:          in.ImageRef,
		Source:            in.Source,
		RegistrySources:   in.RegistrySources,
		OfflineBlobSHA256: in.OfflineBlobSHA256,
		AutoSelect:        in.AutoSelect,
		RollingTag:        in.RollingTag,
		SizeBytes:         in.SizeBytes,
		DownloadBytes:     in.DownloadBytes,
		Deprecated:        in.Deprecated,
		DeprecatedSince:   in.DeprecatedSince,
		Notes:             in.Notes,
		Enabled:           in.Enabled,
		VLLMOmni:          in.VLLMOmni,
		RegistryDigest:    in.RegistryDigest,
		DGPUSupported:     in.DGPUSupported,
		MooncakeSupported: in.MooncakeSupported,
		PDIPC:             in.PDIPC,
		KVMemoryTier:      in.KVMemoryTier,
		KVDiskTier:        in.KVDiskTier,
		KVNeedsHMAOff:     in.KVNeedsHMAOff,
		KVDiskMinKernel:   in.KVDiskMinKernel,
	}
}

func (r *ImageCatalogRepo) ReconcileMissingOfficialImages(seen map[string]struct{}, since string) (int, int, error) {
	if r == nil || r.st == nil {
		return 0, 0, errNilImageCatalogStore
	}
	if r.tx != nil {
		return reconcileMissingOfficialImagesTx(r.tx, r.st, r.rec, seen, since)
	}
	return r.st.ReconcileMissingOfficialImages(seen, since)
}

func mapCatalogStoreErr(err error) error {
	if errors.Is(err, ErrNotFound) {
		return catalogmodel.ErrNotFound
	}
	return err
}

func imageSeriesToCatalogModel(r *ImageSeries) catalogmodel.ImageSeries {
	return catalogmodel.ImageSeries{
		ID:         r.ID,
		Name:       r.Name,
		Engine:     r.Engine,
		Purpose:    r.Purpose,
		Framework:  r.Framework,
		CommonArgs: r.CommonArgs,
		CommonEnv:  r.CommonEnv,
		Source:     r.Source,
		Notes:      r.Notes,
		Enabled:    r.Enabled,
	}
}

func imageToCatalogModel(r *Image) catalogmodel.Image {
	return catalogmodel.Image{
		ID:                r.ID,
		SeriesID:          r.SeriesID,
		Name:              r.Name,
		Purpose:           r.Purpose,
		Engine:            r.Engine,
		EngineVersion:     r.EngineVersion,
		Framework:         r.Framework,
		FrameworkVersion:  r.FrameworkVersion,
		Arch:              r.Arch,
		ImageRef:          r.ImageRef,
		Source:            r.Source,
		RegistrySources:   r.RegistrySources,
		OfflineBlobSHA256: r.OfflineBlobSHA256,
		AutoSelect:        r.AutoSelect,
		RollingTag:        r.RollingTag,
		SizeBytes:         r.SizeBytes,
		DownloadBytes:     r.DownloadBytes,
		Deprecated:        r.Deprecated,
		DeprecatedSince:   r.DeprecatedSince,
		Notes:             r.Notes,
		Enabled:           r.Enabled,
		VLLMOmni:          r.VLLMOmni,
		RegistryDigest:    r.RegistryDigest,
		DGPUSupported:     r.DGPUSupported,
		MooncakeSupported: r.MooncakeSupported,
		PDIPC:             r.PDIPC,
		KVMemoryTier:      r.KVMemoryTier,
		KVDiskTier:        r.KVDiskTier,
		KVNeedsHMAOff:     r.KVNeedsHMAOff,
		KVDiskMinKernel:   r.KVDiskMinKernel,
		CreatedAt:         r.CreatedAt,
	}
}
