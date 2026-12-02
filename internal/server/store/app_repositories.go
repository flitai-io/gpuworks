package store

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// AppBuiltins returns what the server remembers of the built-in apps, by
// name (one read of a table holding one row per built-in app).
func (s *Store) AppBuiltins() (map[string]approw.Builtin, error) {
	var rows []AppBuiltin
	if err := s.reader().Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]approw.Builtin, len(rows))
	for _, r := range rows {
		out[r.Name] = approw.Builtin{Name: r.Name, SeededVersion: r.SeededVersion, SeededDigest: r.SeededDigest, Removed: r.RemovedAt != nil}
	}
	return out, nil
}

// SetAppBuiltinSeeded records the embedded version of a built-in app the
// server last installed or raised it to.
func (s *Store) SetAppBuiltinSeeded(name, version, digest string) error {
	now := time.Now().UTC()
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name"}},
		DoUpdates: clause.Assignments(map[string]any{"seeded_version": version, "seeded_digest": digest, "updated_at": now}),
	}).Create(&AppBuiltin{Name: name, SeededVersion: version, SeededDigest: digest, UpdatedAt: now}).Error
}

// SetAppBuiltinRemoved records that an administrator uninstalled a built-in
// app (removed), or installed it again (not removed).
func (s *Store) SetAppBuiltinRemoved(name string, removed bool) error {
	return setBuiltinRemoved(s.db, name, removed)
}

func setBuiltinRemoved(tx *gorm.DB, name string, removed bool) error {
	now := time.Now().UTC()
	var at *time.Time
	if removed {
		at = &now
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name"}},
		DoUpdates: clause.Assignments(map[string]any{"removed_at": at, "updated_at": now}),
	}).Create(&AppBuiltin{Name: name, RemovedAt: at, UpdatedAt: now}).Error
}

func repositoryFromRow(r AppRepository) approw.Repository {
	out := approw.Repository{ID: r.ID, Name: r.Name, Kind: r.Kind, URL: r.URL, IndexDigest: r.IndexDigest, Serial: r.Serial,
		ErrorCode: r.ErrorCode, ErrorMessage: r.ErrorMessage, CreatedAt: r.CreatedAt.UTC()}
	if r.RefreshedAt != nil {
		at := r.RefreshedAt.UTC()
		out.RefreshedAt = &at
	}
	return out
}

// AppRepositories lists the app repositories, the official one first, then
// the added ones in the order they were added.
func (s *Store) AppRepositories() ([]approw.Repository, error) {
	var rows []AppRepository
	if err := s.reader().Order("CASE WHEN kind = 'official' THEN 0 ELSE 1 END, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]approw.Repository, 0, len(rows))
	for _, r := range rows {
		out = append(out, repositoryFromRow(r))
	}
	return out, nil
}

// AppRepository returns one repository by name, or approw.ErrNotFound.
func (s *Store) AppRepository(name string) (approw.Repository, error) {
	var row AppRepository
	if err := s.reader().Where("name = ?", name).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return approw.Repository{}, errAppRowNotFound
		}
		return approw.Repository{}, err
	}
	return repositoryFromRow(row), nil
}

// CreateAppRepository adds a repository an administrator names by the URL
// of its index; a name or URL already used is approw.ErrRepositoryExists.
func (s *Store) CreateAppRepository(name, url string) (approw.Repository, error) {
	now := time.Now().UTC()
	row := AppRepository{Name: name, Kind: approw.RepositoryKindExtra, URL: url, CreatedAt: now, UpdatedAt: now}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&AppRepository{}).Where("name = ? OR (url <> '' AND url = ?)", name, url).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return approw.ErrRepositoryExists
		}
		return tx.Create(&row).Error
	})
	if err != nil {
		return approw.Repository{}, err
	}
	return repositoryFromRow(row), nil
}

// DeleteAppRepository removes an added repository; the official one, or a
// name no repository has, is approw.ErrNotFound. Apps installed from it stay
// installed.
func (s *Store) DeleteAppRepository(name string) error {
	res := s.db.Where("name = ? AND kind = ?", name, approw.RepositoryKindExtra).Delete(&AppRepository{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errAppRowNotFound
	}
	return nil
}

// SetAppRepositoryIndex records a repository's newly verified index: the
// digest of its bundle and its serial, clearing the last failure.
func (s *Store) SetAppRepositoryIndex(name, digest string, serial uint64) error {
	now := time.Now().UTC()
	return s.updateRepository(name, map[string]any{"index_digest": digest, "serial": serial, "refreshed_at": now,
		"error_code": "", "error_message": "", "updated_at": now})
}

// SetAppRepositoryError records why a repository's refresh failed; its last
// verified index stays.
func (s *Store) SetAppRepositoryError(name, code, message string) error {
	if len(message) > 512 {
		message = message[:512]
	}
	now := time.Now().UTC()
	return s.updateRepository(name, map[string]any{"refreshed_at": now, "error_code": code, "error_message": message, "updated_at": now})
}

func (s *Store) updateRepository(name string, updates map[string]any) error {
	res := s.db.Model(&AppRepository{}).Where("name = ?", name).Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errAppRowNotFound
	}
	return nil
}
