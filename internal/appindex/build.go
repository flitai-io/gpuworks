package appindex

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
)

// ReleaseFile is the optional file beside an app's compose.yaml that says
// what its version changes and when it was released.
const ReleaseFile = "release.json"

// release is ReleaseFile's content.
type release struct {
	Changelog  Text      `json:"changelog"`
	ReleasedAt time.Time `json:"released_at"`
}

// Icon files an app directory may hold, in the order they are looked for.
var iconFiles = []string{"icon.svg", "icon.png"}

// BuildOptions tune Build.
type BuildOptions struct {
	// Known are the accelerator vendors the lint takes.
	Known []string
	// Base is files of an index built before (a directory, a bundle): its
	// versions are kept, so the index lists every version published. A
	// version the source holds again must be the same file.
	Base fs.FS
	// Only, when not empty, are the apps to include; another one is left
	// out.
	Only []string
	// Serial is the index's serial; 0 is the base's plus one, or 1.
	Serial uint64
	// Now stamps generated_at and a version without a release date; zero is
	// the current time.
	Now time.Time
}

// Build reads every app below dir (a directory holding compose.yaml; one
// app's directory is not searched further) and returns the index of their
// versions, with the base's, and the files it lists: index.json and each
// version's compose file at <app>/<version>/compose.yaml. Every file is
// linted with the platform's rules and must name its version.
func Build(dir string, opt BuildOptions) (MemFS, *Index, error) {
	now := opt.Now
	if now.IsZero() {
		now = time.Now()
	}
	now = now.UTC().Truncate(time.Second)
	out := MemFS{}
	x := &Index{Format: Format, GeneratedAt: now, Apps: []App{}}
	if opt.Base != nil {
		base, err := ParseFiles(opt.Base, opt.Known)
		if err != nil {
			return nil, nil, err
		}
		if err := copyIndexFiles(opt.Base, base, out); err != nil {
			return nil, nil, err
		}
		x.Serial = base.Serial
		x.Apps = base.Apps
	}
	dirs, err := appDirs(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, d := range dirs {
		if err := addApp(x, out, d, opt, now); err != nil {
			return nil, nil, err
		}
	}
	if len(opt.Only) > 0 {
		x.Apps = slices.DeleteFunc(x.Apps, func(a App) bool { return !slices.Contains(opt.Only, a.Name) })
		for name := range out {
			app, _, _ := strings.Cut(name, "/")
			if !slices.Contains(opt.Only, app) {
				delete(out, name)
			}
		}
	}
	sort.Slice(x.Apps, func(i, j int) bool { return x.Apps[i].Name < x.Apps[j].Name })
	switch {
	case opt.Serial > 0:
		x.Serial = opt.Serial
	default:
		x.Serial++
	}
	if err := x.Validate(); err != nil {
		return nil, nil, err
	}
	data, err := Marshal(x)
	if err != nil {
		return nil, nil, err
	}
	out[FileName] = data
	if err := Verify(x, out, opt.Known); err != nil {
		return nil, nil, err
	}
	return out, x, nil
}

// copyIndexFiles copies every file x lists from files into out.
func copyIndexFiles(files fs.FS, x *Index, out MemFS) error {
	for _, a := range x.Apps {
		listed := []File{}
		if a.Icon != nil {
			listed = append(listed, *a.Icon)
		}
		for _, v := range a.Versions {
			listed = append(listed, v.Compose)
		}
		for _, f := range listed {
			data, err := fs.ReadFile(files, f.Path)
			if err != nil {
				return err
			}
			out[f.Path] = data
		}
	}
	return nil
}

// appDirs are the directories below dir that hold a compose file, in path
// order; hidden directories, and those named data, node_modules, vendor or
// testdata, are not searched.
func appDirs(dir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		name := d.Name()
		if p != dir && (strings.HasPrefix(name, ".") || slices.Contains([]string{"data", "node_modules", "vendor", "testdata"}, name)) {
			return filepath.SkipDir
		}
		if _, err := appspec.ComposePath(p); err == nil {
			out = append(out, p)
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// addApp adds the version in dir to x and its files to out.
func addApp(x *Index, out MemFS, dir string, opt BuildOptions, now time.Time) error {
	file, err := appspec.ComposePath(dir)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	spec, problems := appspec.Lint(data, opt.Known)
	if len(problems) > 0 {
		return fail(CodeComposeInvalid, file+": "+strconv.Itoa(len(problems))+" problems; the first: "+problems[0].String(),
			"app", filepath.Base(dir), "version", "", "first", problems[0].Code, "count", strconv.Itoa(len(problems)))
	}
	if len(opt.Only) > 0 && !slices.Contains(opt.Only, spec.Name) {
		return nil
	}
	if spec.Version == "" {
		return fail(CodeVersionInvalid, file+": an app in an index names its version (x-gpuworks.version)", "app", spec.Name, "version", "")
	}
	rel := release{ReleasedAt: now}
	if raw, err := os.ReadFile(filepath.Join(dir, ReleaseFile)); err == nil {
		if err := json.Unmarshal(raw, &rel); err != nil {
			return fail(CodeInvalid, filepath.Join(dir, ReleaseFile)+": "+err.Error(), "detail", ReleaseFile)
		}
		if rel.ReleasedAt.IsZero() {
			rel.ReleasedAt = now
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	v := Version{
		Version: spec.Version, Schema: spec.Schema, Requires: Requires{Platform: spec.Requires.Platform},
		Compose: File{Path: path.Join(spec.Name, spec.Version, appspec.ComposeFile), SHA256: Digest(data)},
		Images:  ImagesOf(spec), Capabilities: capabilityNames(spec), Changelog: rel.Changelog, ReleasedAt: rel.ReleasedAt.UTC().Truncate(time.Second),
	}
	app, ok := x.Find(spec.Name)
	if !ok {
		x.Apps = append(x.Apps, App{Name: spec.Name})
		app = &x.Apps[len(x.Apps)-1]
	}
	if prev, ok := app.Find(v.Version); ok {
		if prev.Compose.SHA256 != v.Compose.SHA256 {
			return fail(CodeVersionDuplicate, spec.Name+" "+v.Version+" is already published with other content; give the changed file a new version",
				"app", spec.Name, "version", v.Version)
		}
		return nil
	}
	app.Versions = append(app.Versions, v)
	sort.Slice(app.Versions, func(i, j int) bool {
		c, _ := appspec.CompareVersions(app.Versions[i].Version, app.Versions[j].Version)
		return c > 0
	})
	if app.Versions[0].Version == v.Version {
		app.Title = Text{EN: spec.Title.EN, ZH: spec.Title.ZH}
		app.Description = Text{EN: spec.Description.EN, ZH: spec.Description.ZH}
	}
	out[v.Compose.Path] = data
	for _, name := range iconFiles {
		icon, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		f := File{Path: path.Join(spec.Name, name), SHA256: Digest(icon)}
		app.Icon = &f
		out[f.Path] = icon
		break
	}
	return nil
}

// WriteDir writes files below dir (created as needed). Files dir holds and
// files does not are left alone.
func WriteDir(dir string, files MemFS) error {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		target := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, files[name], 0o644); err != nil {
			return err
		}
	}
	return nil
}
