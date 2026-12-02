package store

import "time"

// AppVersion is one kept version of an installed app (approw.Version): its
// compose file kept whole, which the platform cannot rebuild once it is
// replaced, with the semantic version it names, its sha256 and where it
// came from. An app keeps its current version (apps.current_version_id),
// the versions its instances run and its unfinished job runs were created
// from, and the approw.KeptVersions most recently installed others.
//
// Ownership: platform.
type AppVersion struct {
	ID uint `gorm:"primaryKey"`
	// App with InstalledAt: an app's versions newest first without a sort.
	App string `gorm:"size:40;not null;index:idx_app_versions_app,priority:1;uniqueIndex:idx_app_versions_digest,priority:1"`
	// Version is the file's x-gpuworks.version, "" when it names none.
	Version string `gorm:"size:64;not null;default:''"`
	// Digest is the sha256 (hex) of Compose: one row per distinct file of
	// an app (idx_app_versions_digest), what a job run records.
	Digest string `gorm:"size:64;not null;uniqueIndex:idx_app_versions_digest,priority:2"`
	// Compose is free text: the compose file verbatim, read and written
	// whole and never queried into. Its only Go type is what appspec.Parse
	// returns for it (*appspec.Spec).
	Compose string `gorm:"type:text;not null"`
	// Origin is approw.OriginBuiltin | OriginIndex | OriginImport, and
	// Repository the repository an index version came from ("" otherwise).
	Origin     string `gorm:"size:16;not null"`
	Repository string `gorm:"size:40;not null;default:''"`
	// InstalledAt is when the version was last made current.
	InstalledAt time.Time `gorm:"not null;index:idx_app_versions_app,priority:2"`
}

// AppBuiltin is what the server remembers of a built-in app (approw.Builtin):
// the embedded version it last installed, and whether an administrator
// uninstalled it.
//
// Ownership: platform.
type AppBuiltin struct {
	Name          string `gorm:"primaryKey;size:40"`
	SeededVersion string `gorm:"size:64;not null;default:''"`
	SeededDigest  string `gorm:"size:64;not null;default:''"`
	// RemovedAt is when an administrator uninstalled it; NULL while it is
	// not uninstalled.
	RemovedAt *time.Time
	UpdatedAt time.Time
}

// AppRepository is an app repository the server reads indexes from
// (approw.Repository): the official one, and those administrators add by
// URL. The verified index itself is a bundle on the server's disk, named by
// IndexDigest.
//
// Ownership: platform.
type AppRepository struct {
	ID   uint   `gorm:"primaryKey"`
	Name string `gorm:"size:40;not null;uniqueIndex"`
	// Kind is approw.RepositoryOfficial or approw.RepositoryKindExtra.
	Kind string `gorm:"size:16;not null"`
	// URL is an added repository's index.json address; "" for the official
	// one, which the distribution channel serves.
	URL         string `gorm:"size:1024;not null;default:''"`
	IndexDigest string `gorm:"size:64;not null;default:''"`
	Serial      uint64 `gorm:"not null;default:0"`
	RefreshedAt *time.Time
	// ErrorCode and ErrorMessage are the last refresh's failure (a stable
	// code and its English detail), empty after a success.
	ErrorCode    string `gorm:"size:64;not null;default:''"`
	ErrorMessage string `gorm:"size:512;not null;default:''"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}
