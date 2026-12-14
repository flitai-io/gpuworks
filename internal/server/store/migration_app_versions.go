package store

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// addAppVersions keeps versions of installed apps (app_versions) and moves
// each app's compose file there: every installed app gets one version row,
// its file as installed (the semantic version it names, "" for none; origin
// builtin for a built-in app, import otherwise), which becomes its current
// version (apps.current_version_id) and the version each of its instances
// runs (app_instances.version_id); apps.compose is then dropped, so the
// compose file is still one text column. It also creates app_builtins and
// app_repositories with the official repository's row. It runs again on the
// shape it made without changing it.
func addAppVersions(db *gorm.DB) error {
	if err := db.AutoMigrate(&AppVersion{}, &AppBuiltin{}, &AppRepository{}); err != nil {
		return err
	}
	for _, col := range []struct {
		model         any
		field, column string
	}{
		{&InstalledApp{}, "CurrentVersionID", "current_version_id"},
		{&AppInstance{}, "VersionID", "version_id"},
	} {
		if !db.Migrator().HasColumn(col.model, col.column) {
			if err := db.Migrator().AddColumn(col.model, col.field); err != nil {
				return err
			}
		}
	}
	if db.Migrator().HasColumn("apps", "compose") {
		var rows []installedAppV266
		if err := db.Order("name").Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			v := AppVersion{App: row.Name, Version: versionOf(row.Compose), Digest: composeDigest(row.Compose), Compose: row.Compose,
				Origin: approw.OriginImport, InstalledAt: row.UpdatedAt.UTC()}
			if row.Source == approw.SourceBuiltin {
				v.Origin = approw.OriginBuiltin
			}
			if v.InstalledAt.IsZero() {
				v.InstalledAt = time.Now().UTC()
			}
			if err := db.Create(&v).Error; err != nil {
				return err
			}
			if err := db.Exec(`UPDATE apps SET current_version_id = ? WHERE name = ?`, v.ID, row.Name).Error; err != nil {
				return err
			}
			if err := db.Exec(`UPDATE app_instances SET version_id = ? WHERE app = ?`, v.ID, row.Name).Error; err != nil {
				return err
			}
		}
		if err := db.Exec(`ALTER TABLE apps DROP COLUMN compose`).Error; err != nil {
			return err
		}
	}
	return db.Exec(`INSERT INTO app_repositories (name, kind, url, index_digest, serial, error_code, error_message, created_at, updated_at)
		VALUES (?, ?, '', '', 0, '', '', ?, ?) ON CONFLICT DO NOTHING`, approw.RepositoryOfficial, approw.RepositoryOfficial, time.Now().UTC(), time.Now().UTC()).Error
}

// installedAppV266 is apps as migration 328 left it: the compose file
// inline.
type installedAppV266 struct {
	Name      string
	Source    string
	Compose   string
	UpdatedAt time.Time
}

func (installedAppV266) TableName() string { return "apps" }

// versionOf is the version a stored file names, "" when it names none or no
// longer parses.
func versionOf(compose string) string {
	spec, problems := appspec.Parse([]byte(compose))
	if len(problems) > 0 {
		return ""
	}
	return spec.Version
}

// composeDigest is the sha256 (hex) of a compose file, as job runs record it.
func composeDigest(compose string) string {
	sum := sha256.Sum256([]byte(compose))
	return hex.EncodeToString(sum[:])
}
