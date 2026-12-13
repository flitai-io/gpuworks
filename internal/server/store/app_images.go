package store

import (
	"encoding/json"
	"errors"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// AppImage is an image an app version's services run, with the further
// references to the same image the app declares.
type AppImage = approw.Image

// AppImageSeries names the image series an app's images are registered in.
func AppImageSeries(app string) string { return "app: " + app }

// RegisterAppImages makes each image of an installed app version an entry of
// the image catalog, so it is listed with the other images, its presence on
// each node is tracked, and nodes pull it under the usual pull source rules
// with the app's sources that name it (appspec.ImageSourceNames) as further
// copies: a custom row of purpose app in the app's series. An image the
// catalog already lists (an official, community or another custom row) is
// left as it is; a row this registered before gets the sources the new
// version declares. It returns how many rows it created.
func (s *Store) RegisterAppImages(app string, images []AppImage) (int, error) {
	created := 0
	for _, img := range images {
		var existing Image
		err := s.db.Select("id", "source", "series_id").Where("image_ref = ?", img.Ref).First(&existing).Error
		isNew := errors.Is(err, gorm.ErrRecordNotFound)
		switch {
		case err == nil:
			if !s.appSeriesRow(existing.SeriesID) {
				continue
			}
		case !isNew:
			return created, err
		}
		// Only the sources that name this image are its copies: an app's
		// image_sources list the copies of all its images.
		sources := []string{}
		for _, src := range img.Sources {
			if appspec.ImageSourceNames(src, img.Ref) {
				sources = append(sources, src)
			}
		}
		raw, err := json.Marshal(sources)
		if err != nil {
			return created, err
		}
		if _, err := s.UpsertImage(&Image{ImageRef: img.Ref, Name: img.Ref, Source: "custom", Purpose: ImagePurposeApp,
			SeriesName: AppImageSeries(app), RegistrySources: string(raw), Enabled: true}); err != nil {
			return created, err
		}
		if isNew {
			created++
		}
	}
	return created, nil
}

// appSeriesRow reports whether a series holds app images.
func (s *Store) appSeriesRow(seriesID uint) bool {
	var series ImageSeries
	if err := s.db.Select("purpose").Where("id = ?", seriesID).First(&series).Error; err != nil {
		return false
	}
	return series.Purpose == ImagePurposeApp
}
