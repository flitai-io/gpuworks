package appindex

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"slices"
	"strconv"

	"gpuworks.ai/gpuworks/internal/appspec"
)

// Digest is the sha256 (hex) of data: what an index records for a file and
// what the platform records for an installed compose file.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ReadFile reads one file the index lists from files and checks it against
// its digest and the size limit of its kind.
func ReadFile(files fs.FS, f File, limit int64) ([]byte, error) {
	if err := checkFile(f); err != nil {
		return nil, err
	}
	info, err := fs.Stat(files, f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fail(CodeFileMissing, f.Path+" is listed in the index but missing", "path", f.Path)
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fail(CodeBundle, f.Path+" is not a regular file", "reason", "not_regular", "path", f.Path)
	}
	if info.Size() > limit {
		return nil, fail(CodeLimit, f.Path+" is larger than "+strconv.FormatInt(limit, 10)+" bytes", "what", "file_bytes", "max", strconv.FormatInt(limit, 10))
	}
	data, err := fs.ReadFile(files, f.Path)
	if err != nil {
		return nil, err
	}
	if got := Digest(data); got != f.SHA256 {
		return nil, fail(CodeChecksum, f.Path+": sha256 "+got+" is not the "+f.SHA256+" the index lists", "path", f.Path, "want", f.SHA256, "got", got)
	}
	return data, nil
}

// Compose reads a version's compose file from files, checks its digest,
// lints it with the accelerator vendors known and holds it to what the
// index says of it (Matches).
func Compose(files fs.FS, app string, v Version, known []string) ([]byte, *appspec.Spec, error) {
	data, err := ReadFile(files, v.Compose, MaxComposeBytes)
	if err != nil {
		return nil, nil, err
	}
	spec, problems := appspec.Lint(data, known)
	if len(problems) > 0 {
		return nil, nil, fail(CodeComposeInvalid, app+" "+v.Version+": the compose file has "+strconv.Itoa(len(problems))+" problems; the first: "+problems[0].String(),
			"app", app, "version", v.Version, "first", problems[0].Code, "count", strconv.Itoa(len(problems)))
	}
	if err := Matches(app, v, spec); err != nil {
		return nil, nil, err
	}
	return data, spec, nil
}

// Matches holds a version entry to the compose file it names: the app's
// name, the version, the schema, the platform requirement, the
// capabilities and the images are the file's.
func Matches(app string, v Version, spec *appspec.Spec) error {
	mismatch := func(field string) error {
		return fail(CodeComposeMismatch, app+" "+v.Version+": the index's "+field+" is not the compose file's",
			"app", app, "version", v.Version, "field", field)
	}
	switch {
	case spec.Name != app:
		return mismatch("name")
	case spec.Version != v.Version:
		return mismatch("version")
	case spec.Schema != v.Schema:
		return mismatch("schema")
	case spec.Requires.Platform != v.Requires.Platform:
		return mismatch("requires")
	case !slices.Equal(capabilityNames(spec), nonNil(v.Capabilities)):
		return mismatch("capabilities")
	}
	images := ImagesOf(spec)
	if len(images) != len(v.Images) {
		return mismatch("images")
	}
	for i, img := range images {
		got := v.Images[i]
		if got.Ref != img.Ref || !slices.Equal(nonNil(got.Sources), img.Sources) {
			return mismatch("images")
		}
	}
	return nil
}

func capabilityNames(spec *appspec.Spec) []string {
	out := []string{}
	for _, c := range spec.Capabilities() {
		out = append(out, c.Name)
	}
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ImagesOf lists the images a compose file's services run, each once in
// the order the services name them, each with the file's image_sources
// that name it (appspec.ImageSourceNames: the same repository path below
// the registry host and the same tag or digest) as its further references.
// Digest and size are the publisher's to add.
func ImagesOf(spec *appspec.Spec) []Image {
	out := []Image{}
	for _, svc := range spec.Services {
		if svc.Image == "" || slices.ContainsFunc(out, func(i Image) bool { return i.Ref == svc.Image }) {
			continue
		}
		out = append(out, Image{Ref: svc.Image, Sources: spec.ImageSourcesFor(svc.Image)})
	}
	return out
}

// Verify checks every file an index lists in files: each version's compose
// file (Compose) and each icon (its digest and size). It returns the first
// problem.
func Verify(x *Index, files fs.FS, known []string) error {
	for _, a := range x.Apps {
		if a.Icon != nil {
			if _, err := ReadFile(files, *a.Icon, MaxIconBytes); err != nil {
				return err
			}
		}
		for _, v := range a.Versions {
			if _, _, err := Compose(files, a.Name, v, known); err != nil {
				return err
			}
		}
	}
	return nil
}

// Compatible says whether this platform can install a version: its schema
// is the one appspec reads and its platform requirement allows platform
// (the server's version string; a development build allows everything).
// The refusal is APP_INDEX_SCHEMA_UNSUPPORTED or APP_NEEDS_NEWER_PLATFORM.
func Compatible(app string, v Version, platform string) error {
	if v.Schema != appspec.SchemaVersion {
		return fail(CodeSchemaUnsupported, app+" "+v.Version+" is written in app format schema "+strconv.Itoa(v.Schema)+
			"; this platform reads "+strconv.Itoa(appspec.SchemaVersion),
			"app", app, "version", v.Version, "schema", strconv.Itoa(v.Schema), "want", strconv.Itoa(appspec.SchemaVersion))
	}
	return PlatformAllows(app, v.Version, v.Requires.Platform, platform)
}

// CodeNeedsNewerPlatform: the app's x-gpuworks.requires.platform does not
// allow the running platform.
const CodeNeedsNewerPlatform = "APP_NEEDS_NEWER_PLATFORM" // app, version, requires, platform

// PlatformAllows refuses an app version whose platform requirement does
// not allow the platform whose version string is platform.
func PlatformAllows(app, version, requires, platform string) error {
	if !platformRefused(requires, platform) {
		return nil
	}
	what := app
	if version != "" {
		what += " " + version
	}
	return fail(CodeNeedsNewerPlatform, what+" requires platform "+requires+"; this is "+platform,
		"app", app, "version", version, "requires", requires, "platform", platform)
}

// platformRefused reports whether the requirement requires refuses the
// platform; a requirement that does not parse refuses none.
func platformRefused(requires, platform string) bool {
	r, err := appspec.ParseRequirement(requires)
	return err == nil && !r.AllowsPlatform(platform)
}
