package dto

import "time"

// App versions, indexes and repositories (docs/how-to/run-apps.md
// "Versions" and "Available apps and repositories").

// AppVersionChange is what installing a file changes in an installed app's
// version: From the installed version and To the file's ("" for none), and
// Kind: "upgrade", "downgrade", "same" or "unversioned" (either side names
// no version, so their order is unknown). Refused says the installed
// version's data refuses this downgrade (x-gpuworks.data.downgrade:
// refused): the install needs force.
type AppVersionChange struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Kind    string `json:"kind"`
	Refused bool   `json:"refused"`
}

// AppUpdate is a newer version than the installed one that a repository
// the app's updates come from offers and this platform can install.
type AppUpdate struct {
	Version    string `json:"version"`
	Repository string `json:"repository"`
}

// AppVersionEntry is one kept version of an installed app: its row ID, its
// version ("" for a file that names none), the sha256 of its compose file,
// where it came from (origin builtin, index or import; repository for an
// index), when it was last made current, whether it is current, how many
// instances run it, what moving the app to it would be (Kind, as
// AppVersionChange's; "same" for the current one), and whether that move
// is a downgrade the current version's data refuses.
type AppVersionEntry struct {
	ID               uint      `json:"id"`
	Version          string    `json:"version"`
	Digest           string    `json:"digest"`
	Origin           string    `json:"origin"`
	Repository       string    `json:"repository"`
	InstalledAt      time.Time `json:"installed_at"`
	Current          bool      `json:"current"`
	Instances        int       `json:"instances"`
	Kind             string    `json:"kind"`
	DowngradeRefused bool      `json:"downgrade_refused"`
}

// AppRollbackRequest installs a kept version again: by ID, or by version
// (the most recently installed kept one of that version). Force installs a
// downgrade the current version's data refuses. Instance moves that
// instance alone. Grants are the granted risky capabilities, as an
// import's; null keeps the app's grants for what the version declares.
type AppRollbackRequest struct {
	ID       uint     `json:"id"`
	Version  string   `json:"version"`
	Force    bool     `json:"force"`
	Instance string   `json:"instance"`
	Grants   []string `json:"grants"`
	// Actor is AppImportRequest.Actor.
	Actor string `json:"-"`
}

// AppInstallRequest installs a version a repository offers ("" Version:
// its newest), or moves the installed app, or Instance alone, to it.
// Grants and Force are an import's.
type AppInstallRequest struct {
	Repository string   `json:"repository"`
	App        string   `json:"app"`
	Version    string   `json:"version"`
	Grants     []string `json:"grants"`
	Force      bool     `json:"force"`
	Instance   string   `json:"instance"`
	// Actor is AppImportRequest.Actor.
	Actor string `json:"-"`
}

// AppReason is a stable code with the values its text is built from and the
// English fallback.
type AppReason struct {
	Code    string            `json:"code"`
	Params  map[string]string `json:"params"`
	Message string            `json:"message"`
}

// AppRepository is one repository the server reads apps from. Kind is
// "builtin" (the index embedded in the server), "official" (read from the
// distribution channel or uploaded) or "extra" (added by an administrator
// by URL). Serial is its index's serial, RefreshedAt when it was last read
// (null for never; always null for builtin), Apps how many apps its index
// lists, Cached whether this server holds its index, Error why its last
// refresh failed or its index cannot be read (null when neither).
type AppRepository struct {
	Name        string     `json:"name"`
	Kind        string     `json:"kind"`
	URL         string     `json:"url"`
	Serial      uint64     `json:"serial"`
	RefreshedAt *time.Time `json:"refreshed_at"`
	Apps        int        `json:"apps"`
	Cached      bool       `json:"cached"`
	Error       *AppReason `json:"error"`
}

// AppRepositoryCreateRequest adds a repository: a name (a lowercase letter,
// then up to 39 lowercase letters, digits or hyphens; not builtin or
// official) and the http(s) URL of its index.json.
type AppRepositoryCreateRequest struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// AppAvailableList is what the repositories offer, and the repositories
// whose index this server cannot read.
type AppAvailableList struct {
	Items  []AppAvailable         `json:"items"`
	Errors []AppRepositoryProblem `json:"errors"`
}

// AppRepositoryProblem is a repository whose index cannot be read.
type AppRepositoryProblem struct {
	Repository string            `json:"repository"`
	Code       string            `json:"code"`
	Params     map[string]string `json:"params"`
	Message    string            `json:"message"`
}

// AppAvailable is one app a repository offers, with every version it keeps
// newest first and what is installed under that name (null when nothing).
// Action is what the console offers for it: "install" (nothing of that name
// is installed and a version installs here), "upgrade" (the newest version
// that installs here is above the installed one), or "none"; Target is that
// version ("" with none).
type AppAvailable struct {
	Repository  string                 `json:"repository"`
	Name        string                 `json:"name"`
	Title       AppText                `json:"title"`
	Description AppText                `json:"description"`
	Installed   *AppAvailableInstalled `json:"installed"`
	Versions    []AppAvailableVersion  `json:"versions"`
	Action      string                 `json:"action"`
	Target      string                 `json:"target"`
}

// AppAvailableInstalled is the installed app of an available app's name:
// its current version, its source and where that version came from.
type AppAvailableInstalled struct {
	Version    string `json:"version"`
	Source     string `json:"source"`
	Origin     string `json:"origin"`
	Repository string `json:"repository"`
}

// AppAvailableVersion is one version a repository offers: what it requires
// of the platform, whether this platform can install it (Reason, when not:
// APP_NEEDS_NEWER_PLATFORM, APP_INDEX_SCHEMA_UNSUPPORTED), the capabilities
// its file declares, its changelog, release date and images.
type AppAvailableVersion struct {
	Version      string              `json:"version"`
	Requires     string              `json:"requires"`
	Installable  bool                `json:"installable"`
	Reason       *AppReason          `json:"reason"`
	Capabilities []string            `json:"capabilities"`
	Changelog    AppText             `json:"changelog"`
	ReleasedAt   time.Time           `json:"released_at"`
	Images       []AppAvailableImage `json:"images"`
}

// AppAvailableImage is an image a version runs: its reference, its digest
// and size when the repository knows them ("" and 0 otherwise), and the
// further references to it.
type AppAvailableImage struct {
	Ref       string   `json:"ref"`
	Digest    string   `json:"digest"`
	Sources   []string `json:"sources"`
	SizeBytes int64    `json:"size_bytes"`
}

// AppBundleUploadRequest uploads an app index bundle for the official
// repository: a tar or tar.gz of index.json and the files it lists, as
// `gpuworks app index build --bundle` writes it, base64-encoded (the JSON
// encoding of a byte slice).
type AppBundleUploadRequest struct {
	Bundle []byte `json:"bundle"`
}
