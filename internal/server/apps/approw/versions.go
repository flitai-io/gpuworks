package approw

import (
	"errors"
	"time"
)

// Origins of an installed app version: where its compose file came from.
const (
	// OriginBuiltin: the index embedded in the server.
	OriginBuiltin = "builtin"
	// OriginIndex: a repository's index (Repository names it).
	OriginIndex = "index"
	// OriginImport: a file an administrator imported by hand.
	OriginImport = "import"
)

// KeptVersions is how many versions of an app are kept besides its
// current one, the newest installed first; a version an instance runs, or
// a job run that has not ended was created from, is kept as well.
const KeptVersions = 5

// Version is one kept version of an installed app: the compose file
// verbatim, its sha256 (Digest), its semantic version ("" for a file that
// names none), where it came from, and when it was last made current.
type Version struct {
	ID          uint
	App         string
	Version     string
	Digest      string
	Compose     string
	Origin      string
	Repository  string
	InstalledAt time.Time
}

// Content is what is installed: an app's compose file with its version and
// where it came from. The store keeps one version row per distinct file.
type Content struct {
	Compose    string
	Version    string
	Digest     string
	Origin     string
	Repository string
}

// Builtin is what the server remembers of a built-in app: the embedded
// version it last installed or raised it to (so a later start raises it
// only when the embedded version changes), and whether an administrator
// uninstalled it (so it is not installed again).
type Builtin struct {
	Name          string
	SeededVersion string
	SeededDigest  string
	Removed       bool
}

// Repository kinds.
const (
	// RepositoryEmbedded: the index embedded in the server; not a row.
	RepositoryEmbedded = "builtin"
	// RepositoryOfficial: the official repository, read from the
	// distribution channel or from a bundle an administrator uploads.
	RepositoryOfficial = "official"
	// RepositoryKindExtra: a repository an administrator added by the URL
	// of its index.json.
	RepositoryKindExtra = "extra"
)

// Repository is an app repository the server reads indexes from. IndexDigest
// is the sha256 of the bundle of its last verified index (kept on the
// server's disk), Serial that index's serial; ErrorCode and ErrorMessage
// say why the last refresh failed ("" when it did not).
type Repository struct {
	ID           uint
	Name         string
	Kind         string
	URL          string
	IndexDigest  string
	Serial       uint64
	RefreshedAt  *time.Time
	ErrorCode    string
	ErrorMessage string
	CreatedAt    time.Time
}

// ErrRepositoryExists: a repository of that name or URL exists.
var ErrRepositoryExists = errors.New("an app repository of that name or URL exists")

// ErrVersionNotKept: no kept version of the app matches.
var ErrVersionNotKept = errors.New("the app keeps no such version")

// Image is an image an app version's services run, with the further
// references to the same image the app declares (its image_sources).
type Image struct {
	Ref     string
	Sources []string
}
