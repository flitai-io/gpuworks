// Package appindex reads and writes the app index (docs/reference/app-index.md):
// index.json, which lists the versions of apps a repository offers, beside
// the compose file of each version, checked by its sha256. The platform reads
// it from the index embedded in the server, from the official repository
// (the distribution channel, or a bundle an administrator uploads) and from
// further repositories an administrator adds; `gpuworks app index build`
// writes it from a directory of apps.
//
// The package is a leaf: appspec and the standard library, no I/O beyond the
// directories Build and ReadDir are given.
package appindex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
)

// Format is the index layout this package reads and writes. An index of
// another format is refused, not guessed at.
const Format = 1

// FileName is the index's name within a repository.
const FileName = "index.json"

// Limits of an index.
const (
	MaxApps          = 512
	MaxVersions      = 64 // per app
	MaxImages        = 16 // per version
	MaxSources       = 16 // per image
	MaxIndexBytes    = 4 << 20
	MaxComposeBytes  = 1 << 20
	MaxIconBytes     = 256 << 10
	maxPathLength    = 256
	maxTextLength    = 4096
	maxRefLength     = 512
	maxChangelogSize = 8192
)

// Index is one repository's index.json.
type Index struct {
	Format int `json:"format"`
	// Serial increases with every index a repository publishes; a reader
	// refuses one lower than the one it has.
	Serial      uint64    `json:"serial"`
	GeneratedAt time.Time `json:"generated_at"`
	// Apps are sorted by name.
	Apps []App `json:"apps"`
}

// Text is a string in the languages the console speaks.
type Text struct {
	EN string `json:"en"`
	ZH string `json:"zh"`
}

// App is one app a repository offers, with every version it keeps.
type App struct {
	Name        string `json:"name"`
	Title       Text   `json:"title"`
	Description Text   `json:"description"`
	// Icon is an image file beside the index (SVG or PNG); nil for none.
	Icon *File `json:"icon,omitempty"`
	// Versions are sorted newest first.
	Versions []Version `json:"versions"`
}

// File is a file beside the index: its path relative to the index and the
// sha256 (hex) of its content.
type File struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Version is one version of an app. Schema, Requires, Capabilities and
// Images repeat what the compose file says, so a reader decides before
// fetching it; Verify holds them to the file.
type Version struct {
	Version      string    `json:"version"`
	Schema       int       `json:"schema"`
	Requires     Requires  `json:"requires"`
	Compose      File      `json:"compose"`
	Images       []Image   `json:"images"`
	Capabilities []string  `json:"capabilities"`
	Changelog    Text      `json:"changelog"`
	ReleasedAt   time.Time `json:"released_at"`
}

// Requires is the compose file's x-gpuworks.requires.
type Requires struct {
	Platform string `json:"platform,omitempty"`
}

// Image is one image the version's services run: its reference, its digest
// when the publisher knows it, the further references to the same image
// (the file's image_sources that name it, appspec.ImageSourceNames), and its
// size when known.
type Image struct {
	Ref       string   `json:"ref"`
	Digest    string   `json:"digest,omitempty"`
	Sources   []string `json:"sources"`
	SizeBytes int64    `json:"size_bytes,omitempty"`
}

// Find returns the app named name.
func (x *Index) Find(name string) (*App, bool) {
	for i := range x.Apps {
		if x.Apps[i].Name == name {
			return &x.Apps[i], true
		}
	}
	return nil, false
}

// Find returns the version v of the app.
func (a *App) Find(v string) (*Version, bool) {
	for i := range a.Versions {
		if a.Versions[i].Version == v {
			return &a.Versions[i], true
		}
	}
	return nil, false
}

// Error is a problem with an index or a bundle: a stable code, the values
// its text is built from, and an English fallback.
type Error struct {
	Code    string
	Params  map[string]string
	Message string
}

func (e *Error) Error() string { return e.Message }

func fail(code, message string, kv ...string) *Error {
	params := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		params[kv[i]] = kv[i+1]
	}
	return &Error{Code: code, Params: params, Message: message}
}

// Codes of Error.
const (
	CodeInvalid           = "APP_INDEX_INVALID"            // detail: the JSON decoder's report, or what is wrong
	CodeFormat            = "APP_INDEX_FORMAT"             // format, want
	CodeAppName           = "APP_INDEX_APP_NAME"           // app
	CodeAppDuplicate      = "APP_INDEX_APP_DUPLICATE"      // app
	CodeAppOrder          = "APP_INDEX_APP_ORDER"          // app: apps are not sorted by name
	CodeVersionInvalid    = "APP_INDEX_VERSION_INVALID"    // app, version
	CodeVersionDuplicate  = "APP_INDEX_VERSION_DUPLICATE"  // app, version
	CodeVersionOrder      = "APP_INDEX_VERSION_ORDER"      // app, version: versions are not newest first
	CodePath              = "APP_INDEX_PATH"               // path, reason
	CodeChecksum          = "APP_INDEX_CHECKSUM"           // path, want, got
	CodeFileMissing       = "APP_INDEX_FILE_MISSING"       // path
	CodeComposeInvalid    = "APP_INDEX_COMPOSE_INVALID"    // app, version, first, count
	CodeComposeMismatch   = "APP_INDEX_COMPOSE_MISMATCH"   // app, version, field
	CodeSchemaUnsupported = "APP_INDEX_SCHEMA_UNSUPPORTED" // app, version, schema, want
	CodeLimit             = "APP_INDEX_LIMIT"              // what, max
	CodeBundle            = "APP_INDEX_BUNDLE"             // reason, path
)

// Parse decodes index.json and checks its shape: the format, the names and
// versions (unique, in order), the files' paths and digests and the limits.
// Whether a version's compose file is the one it describes is Verify's to
// say, and whether this platform can install it Compatible's.
func Parse(data []byte) (*Index, error) {
	if len(data) > MaxIndexBytes {
		return nil, fail(CodeLimit, "index.json is larger than "+strconv.Itoa(MaxIndexBytes)+" bytes", "what", "index_bytes", "max", strconv.Itoa(MaxIndexBytes))
	}
	var probe struct {
		Format *int `json:"format"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, fail(CodeInvalid, "index.json is not valid JSON: "+err.Error(), "detail", err.Error())
	}
	if probe.Format == nil || *probe.Format != Format {
		got := "missing"
		if probe.Format != nil {
			got = strconv.Itoa(*probe.Format)
		}
		return nil, fail(CodeFormat, "index format "+got+" is not supported (this version reads "+strconv.Itoa(Format)+")",
			"format", got, "want", strconv.Itoa(Format))
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var x Index
	if err := dec.Decode(&x); err != nil {
		return nil, fail(CodeInvalid, "index.json does not read: "+err.Error(), "detail", err.Error())
	}
	if err := x.Validate(); err != nil {
		return nil, err
	}
	return &x, nil
}

// Validate checks the shape Parse checks.
func (x *Index) Validate() error {
	if x.Format != Format {
		return fail(CodeFormat, "index format "+strconv.Itoa(x.Format)+" is not supported", "format", strconv.Itoa(x.Format), "want", strconv.Itoa(Format))
	}
	if len(x.Apps) > MaxApps {
		return fail(CodeLimit, "the index lists more than "+strconv.Itoa(MaxApps)+" apps", "what", "apps", "max", strconv.Itoa(MaxApps))
	}
	if x.Apps == nil {
		return fail(CodeInvalid, "apps is required (an empty index lists [])", "detail", "apps")
	}
	paths := map[string]string{}
	usePath := func(f File, owner string) error {
		if err := checkFile(f); err != nil {
			return err
		}
		if other, ok := paths[f.Path]; ok {
			return fail(CodePath, f.Path+" is used by "+other+" and "+owner, "path", f.Path, "reason", "duplicate")
		}
		paths[f.Path] = owner
		return nil
	}
	for i, a := range x.Apps {
		if !appspec.ValidName(a.Name) {
			return fail(CodeAppName, strconv.Quote(a.Name)+" is not an app name ([a-z][a-z0-9-]{0,39})", "app", a.Name)
		}
		if i > 0 {
			switch c := strings.Compare(x.Apps[i-1].Name, a.Name); {
			case c == 0:
				return fail(CodeAppDuplicate, "app "+a.Name+" is listed twice", "app", a.Name)
			case c > 0:
				return fail(CodeAppOrder, "apps are not sorted by name at "+a.Name, "app", a.Name)
			}
		}
		if err := checkText(a.Title, "title of "+a.Name, true); err != nil {
			return err
		}
		if err := checkText(a.Description, "description of "+a.Name, true); err != nil {
			return err
		}
		if a.Icon != nil {
			if err := usePath(*a.Icon, "the icon of "+a.Name); err != nil {
				return err
			}
		}
		if len(a.Versions) == 0 {
			return fail(CodeInvalid, "app "+a.Name+" lists no version", "detail", "versions")
		}
		if len(a.Versions) > MaxVersions {
			return fail(CodeLimit, "app "+a.Name+" lists more than "+strconv.Itoa(MaxVersions)+" versions", "what", "versions", "max", strconv.Itoa(MaxVersions))
		}
		for j, v := range a.Versions {
			if !appspec.ValidVersion(v.Version) {
				return fail(CodeVersionInvalid, "app "+a.Name+": "+strconv.Quote(v.Version)+" is not a semantic version", "app", a.Name, "version", v.Version)
			}
			if j > 0 {
				c, _ := appspec.CompareVersions(a.Versions[j-1].Version, v.Version)
				switch {
				case c == 0:
					return fail(CodeVersionDuplicate, "app "+a.Name+" lists version "+v.Version+" twice", "app", a.Name, "version", v.Version)
				case c < 0:
					return fail(CodeVersionOrder, "app "+a.Name+": versions are not newest first at "+v.Version, "app", a.Name, "version", v.Version)
				}
			}
			if err := checkVersion(a.Name, v); err != nil {
				return err
			}
			if err := usePath(v.Compose, a.Name+" "+v.Version); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkVersion(app string, v Version) error {
	if v.Schema <= 0 {
		return fail(CodeInvalid, app+" "+v.Version+": schema is required", "detail", "schema")
	}
	if v.Requires.Platform != "" {
		if _, err := appspec.ParseRequirement(v.Requires.Platform); err != nil {
			return fail(CodeInvalid, app+" "+v.Version+": requires.platform: "+err.Error(), "detail", "requires.platform")
		}
	}
	if err := checkText(v.Changelog, "changelog of "+app+" "+v.Version, false); err != nil {
		return err
	}
	if len(v.Images) > MaxImages {
		return fail(CodeLimit, app+" "+v.Version+" lists more than "+strconv.Itoa(MaxImages)+" images", "what", "images", "max", strconv.Itoa(MaxImages))
	}
	for _, img := range v.Images {
		if !validRef(img.Ref) {
			return fail(CodeInvalid, app+" "+v.Version+": image "+strconv.Quote(img.Ref)+" is not a reference", "detail", "images.ref")
		}
		if img.Digest != "" && !validImageDigest(img.Digest) {
			return fail(CodeInvalid, app+" "+v.Version+": image digest "+strconv.Quote(img.Digest)+" is not sha256:<64 hex>", "detail", "images.digest")
		}
		if img.SizeBytes < 0 {
			return fail(CodeInvalid, app+" "+v.Version+": image size below 0", "detail", "images.size_bytes")
		}
		if len(img.Sources) > MaxSources {
			return fail(CodeLimit, app+" "+v.Version+": image "+img.Ref+" lists more than "+strconv.Itoa(MaxSources)+" sources", "what", "sources", "max", strconv.Itoa(MaxSources))
		}
		for _, s := range img.Sources {
			if !validRef(s) {
				return fail(CodeInvalid, app+" "+v.Version+": source "+strconv.Quote(s)+" is not a reference", "detail", "images.sources")
			}
		}
	}
	for _, c := range v.Capabilities {
		if !appspec.KnownCapability(c) {
			return fail(CodeInvalid, app+" "+v.Version+": capability "+strconv.Quote(c)+" is unknown", "detail", "capabilities")
		}
	}
	return nil
}

func checkText(t Text, what string, required bool) error {
	if len(t.EN) > maxTextLength || len(t.ZH) > maxTextLength {
		return fail(CodeLimit, what+" is longer than "+strconv.Itoa(maxTextLength)+" bytes", "what", "text", "max", strconv.Itoa(maxTextLength))
	}
	if required && (strings.TrimSpace(t.EN) == "" || strings.TrimSpace(t.ZH) == "") {
		return fail(CodeInvalid, what+" needs both en and zh", "detail", what)
	}
	return nil
}

func validRef(s string) bool {
	return s != "" && len(s) <= maxRefLength && !strings.ContainsAny(s, " \t\r\n")
}

func validImageDigest(s string) bool {
	hex, ok := strings.CutPrefix(s, "sha256:")
	return ok && ValidSHA256(hex)
}

// ValidSHA256 reports whether s is a sha256 in lower-case hex.
func ValidSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// checkFile checks a file's path (CleanPath) and digest.
func checkFile(f File) error {
	if err := CleanPath(f.Path); err != nil {
		return err
	}
	if !ValidSHA256(f.SHA256) {
		return fail(CodeInvalid, f.Path+": sha256 is not 64 lower-case hex digits", "detail", "sha256")
	}
	return nil
}

// CleanPath refuses a path that is not a clean, relative, slash-separated
// path below the index: absolute, with "..", ".", an empty element, a
// backslash or a control character, or too long.
func CleanPath(p string) error {
	reason := ""
	switch {
	case p == "":
		reason = "empty"
	case len(p) > maxPathLength:
		reason = "too_long"
	case strings.HasPrefix(p, "/"):
		reason = "absolute"
	case strings.ContainsAny(p, "\\\x00") || strings.IndexFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0:
		reason = "character"
	case path.Clean(p) != p || p == "." || slices.Contains(strings.Split(p, "/"), ".."):
		reason = "not_clean"
	case p == FileName:
		reason = "reserved"
	}
	if reason != "" {
		return fail(CodePath, fmt.Sprintf("path %q is not a clean relative path (%s)", p, reason), "path", p, "reason", reason)
	}
	return nil
}

// Marshal writes an index as the build writes it: indented, with a final
// newline.
func Marshal(x *Index) ([]byte, error) {
	out, err := json.MarshalIndent(x, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}
