package appindex

import (
	"archive/tar"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var known = []string{"nvidia", "ascend"}

// composeFile is a valid app file named name at version (none when "").
func composeFile(name, version, extra string) string {
	meta := ""
	if version != "" {
		meta = "  version: \"" + version + "\"\n"
	}
	return "name: " + name + "\n" +
		"x-gpuworks:\n" +
		"  schema: 2\n" +
		"  title: {en: " + name + ", zh: " + name + "}\n" +
		"  description: {en: The " + name + " app, zh: 应用 " + name + "}\n" +
		meta + extra +
		"services:\n" +
		"  web:\n" +
		"    image: example/" + name + ":" + strings.ReplaceAll(version+"x", "+", "-") + "\n" +
		"    x-gpuworks:\n" +
		"      web: {health_path: /healthz}\n"
}

// appDir writes an app directory below root.
func appDir(t *testing.T, root, dir, compose string, extra map[string]string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(dir))
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, content := range extra {
		if err := os.WriteFile(filepath.Join(p, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func codeOf(t *testing.T, err error) string {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("error %v is not an index error", err)
	}
	return e.Code
}

var fixed = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

// Build reads every app directory (nested ones too, not their data),
// lints each, and lays the files out by app and version; a second build
// over the first keeps its versions, so the index lists every version
// published, newest first.
func TestBuildListsEveryVersionNewestFirst(t *testing.T) {
	src := t.TempDir()
	appDir(t, src, "hello", composeFile("hello", "0.2.0", ""), map[string]string{
		"release.json": `{"changelog":{"en":"First release","zh":"首个版本"},"released_at":"2026-11-30T00:00:00Z"}`,
		"icon.svg":     "<svg/>",
	})
	appDir(t, src, "examples/notes", composeFile("notes", "1.0.0", "  requires: {platform: \">=26.12\"}\n"), nil)
	appDir(t, src, "hello/data/stray", composeFile("stray", "1.0.0", ""), nil)
	files, x, err := Build(src, BuildOptions{Known: known, Now: fixed})
	if err != nil {
		t.Fatal(err)
	}
	if x.Serial != 1 || len(x.Apps) != 2 || x.Apps[0].Name != "hello" || x.Apps[1].Name != "notes" {
		t.Fatalf("index %+v", x)
	}
	hello := x.Apps[0]
	if hello.Icon == nil || hello.Icon.Path != "hello/icon.svg" || hello.Versions[0].Changelog.ZH != "首个版本" ||
		!hello.Versions[0].ReleasedAt.Equal(time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("hello %+v", hello)
	}
	notes := x.Apps[1].Versions[0]
	if notes.Requires.Platform != ">=26.12" || notes.Compose.Path != "notes/1.0.0/compose.yaml" || !notes.ReleasedAt.Equal(fixed) ||
		len(notes.Images) != 1 || notes.Images[0].Ref != "example/notes:1.0.0x" || len(notes.Capabilities) != 0 {
		t.Fatalf("notes %+v", notes)
	}
	// The next release bumps hello; the build over the first keeps 0.2.0.
	appDir(t, src, "hello", composeFile("hello", "0.3.0", ""), nil)
	files2, x2, err := Build(src, BuildOptions{Known: known, Base: files, Now: fixed.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if x2.Serial != 2 || len(x2.Apps[0].Versions) != 2 || x2.Apps[0].Versions[0].Version != "0.3.0" || x2.Apps[0].Versions[1].Version != "0.2.0" {
		t.Fatalf("second index %+v", x2.Apps[0])
	}
	if _, err := ParseFiles(files2, known); err != nil {
		t.Fatal(err)
	}
	// Published versions are immutable: the same version with other
	// content is refused.
	appDir(t, src, "hello", composeFile("hello", "0.3.0", "  image_sources: [mirror.example/hello:0.3.0x]\n"), nil)
	if _, _, err := Build(src, BuildOptions{Known: known, Base: files2, Now: fixed}); codeOf(t, err) != CodeVersionDuplicate {
		t.Fatalf("changed 0.3.0: %v", err)
	}
	// Only narrows the index to some apps.
	_, only, err := Build(src, BuildOptions{Known: known, Base: files2, Only: []string{"notes"}, Serial: 9})
	if err != nil || len(only.Apps) != 1 || only.Serial != 9 {
		t.Fatalf("only notes: %+v %v", only, err)
	}
}

// An app in an index names its version, and a file with problems is not
// built.
func TestBuildRefusesUnversionedAndInvalidFiles(t *testing.T) {
	src := t.TempDir()
	appDir(t, src, "hello", composeFile("hello", "", ""), nil)
	if _, _, err := Build(src, BuildOptions{Known: known}); codeOf(t, err) != CodeVersionInvalid {
		t.Fatalf("unversioned: %v", err)
	}
	appDir(t, src, "hello", composeFile("hello", "1.0.0", "  bogus: 1\n"), nil)
	if _, _, err := Build(src, BuildOptions{Known: known}); codeOf(t, err) != CodeComposeInvalid {
		t.Fatalf("invalid: %v", err)
	}
}

func built(t *testing.T) (MemFS, *Index) {
	t.Helper()
	src := t.TempDir()
	appDir(t, src, "hello", composeFile("hello", "1.0.0", ""), nil)
	files, x, err := Build(src, BuildOptions{Known: known, Now: fixed})
	if err != nil {
		t.Fatal(err)
	}
	return files, x
}

func withIndex(t *testing.T, files MemFS, edit func(*Index)) MemFS {
	t.Helper()
	x, err := Parse(files[FileName])
	if err != nil {
		t.Fatal(err)
	}
	edit(x)
	data, err := Marshal(x)
	if err != nil {
		t.Fatal(err)
	}
	out := MemFS{}
	for k, v := range files {
		out[k] = v
	}
	out[FileName] = data
	return out
}

// Parse and Verify refuse each kind of broken index with its own code.
func TestParseAndVerifyRefuseBrokenIndexes(t *testing.T) {
	files, _ := built(t)
	cases := map[string]struct {
		files MemFS
		code  string
	}{
		"bad checksum": {func() MemFS {
			f := withIndex(t, files, func(*Index) {})
			f["hello/1.0.0/compose.yaml"] = append([]byte("# edited\n"), f["hello/1.0.0/compose.yaml"]...)
			return f
		}(), CodeChecksum},
		"missing file": {func() MemFS {
			f := withIndex(t, files, func(*Index) {})
			delete(f, "hello/1.0.0/compose.yaml")
			return f
		}(), CodeFileMissing},
		"duplicate version": {withIndex(t, files, func(x *Index) {
			x.Apps[0].Versions = append(x.Apps[0].Versions, x.Apps[0].Versions[0])
		}), CodeVersionDuplicate},
		"versions out of order": {withIndex(t, files, func(x *Index) {
			older := x.Apps[0].Versions[0]
			older.Version, older.Compose.Path = "0.9.0", "hello/0.9.0/compose.yaml"
			x.Apps[0].Versions = append([]Version{older}, x.Apps[0].Versions...)
		}), CodeVersionOrder},
		"duplicate app": {withIndex(t, files, func(x *Index) { x.Apps = append(x.Apps, x.Apps[0]) }), CodeAppDuplicate},
		"bad name":      {withIndex(t, files, func(x *Index) { x.Apps[0].Name = "Hello" }), CodeAppName},
		"bad version":   {withIndex(t, files, func(x *Index) { x.Apps[0].Versions[0].Version = "v1" }), CodeVersionInvalid},
		"traversal": {withIndex(t, files, func(x *Index) {
			x.Apps[0].Versions[0].Compose.Path = "../etc/passwd"
		}), CodePath},
		"absolute": {withIndex(t, files, func(x *Index) {
			x.Apps[0].Versions[0].Compose.Path = "/etc/passwd"
		}), CodePath},
		"short digest": {withIndex(t, files, func(x *Index) { x.Apps[0].Versions[0].Compose.SHA256 = "abc" }), CodeInvalid},
		"mismatched capabilities": {withIndex(t, files, func(x *Index) {
			x.Apps[0].Versions[0].Capabilities = []string{"gateway"}
		}), CodeComposeMismatch},
		"mismatched requires": {withIndex(t, files, func(x *Index) {
			x.Apps[0].Versions[0].Requires.Platform = ">=26.12"
		}), CodeComposeMismatch},
		"mismatched image": {withIndex(t, files, func(x *Index) {
			x.Apps[0].Versions[0].Images[0].Ref = "example/other:1"
		}), CodeComposeMismatch},
		"unknown format": {MemFS{FileName: []byte(`{"format":2,"apps":[]}`)}, CodeFormat},
		"no format":      {MemFS{FileName: []byte(`{"apps":[]}`)}, CodeFormat},
		"unknown field":  {MemFS{FileName: []byte(`{"format":1,"apps":[],"extra":1}`)}, CodeInvalid},
		"not json":       {MemFS{FileName: []byte(`{`)}, CodeInvalid},
	}
	for name, c := range cases {
		_, err := ParseFiles(c.files, known)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if got := codeOf(t, err); got != c.code {
			t.Errorf("%s: %s (%v), want %s", name, got, err, c.code)
		}
	}
	if _, err := ParseFiles(MemFS{FileName: []byte(`{"format":1,"serial":0,"generated_at":"2026-12-01T00:00:00Z","apps":[]}`)}, known); err != nil {
		t.Fatalf("empty index: %v", err)
	}
}

// Whether a version installs here is its schema and its platform
// requirement against the running platform.
func TestCompatibleReadsSchemaAndRequirement(t *testing.T) {
	v := Version{Version: "1.0.0", Schema: 2, Requires: Requires{Platform: ">=26.12"}}
	if err := Compatible("hello", v, "v26.12.0"); err != nil {
		t.Fatal(err)
	}
	if err := Compatible("hello", v, "dev"); err != nil {
		t.Fatal(err)
	}
	if err := Compatible("hello", v, "v26.11.4"); codeOf(t, err) != CodeNeedsNewerPlatform {
		t.Fatalf("26.11: %v", err)
	}
	v.Schema = 3
	if err := Compatible("hello", v, "v26.12.0"); codeOf(t, err) != CodeSchemaUnsupported {
		t.Fatalf("schema 3: %v", err)
	}
}

func tarOf(t *testing.T, entries ...tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, h := range entries {
		data := make([]byte, h.Size)
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A bundle round-trips through WriteBundle and ReadBundle (gzip or plain,
// with ./ prefixes as tar -C dir . writes them); a bundle with a path
// outside, a link, a duplicate, too many or too large files, or no index is
// refused before anything is parsed.
func TestBundlesReadSafely(t *testing.T) {
	files, _ := built(t)
	var gz bytes.Buffer
	if err := WriteBundle(&gz, files); err != nil {
		t.Fatal(err)
	}
	got, err := ReadBundle(bytes.NewReader(gz.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseFiles(got, known); err != nil {
		t.Fatal(err)
	}
	var again bytes.Buffer
	if err := WriteBundle(&again, got); err != nil || !bytes.Equal(again.Bytes(), gz.Bytes()) {
		t.Fatalf("bundle bytes differ for the same files: %v", err)
	}
	plain := tarOf(t, tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755}, tar.Header{Name: "./index.json", Typeflag: tar.TypeReg, Size: 2, Mode: 0o644})
	if m, err := ReadBundle(bytes.NewReader(plain)); err != nil || len(m) != 1 {
		t.Fatalf("plain tar: %v %v", m, err)
	}
	index := tar.Header{Name: "index.json", Typeflag: tar.TypeReg, Size: 2, Mode: 0o644}
	for name, c := range map[string]struct {
		data []byte
		code string
	}{
		"not a tar":   {[]byte("this is not a tar archive, not at all, and it is long enough to read a header from........................................................................................................................................................................................................................................................................................................................................................................................................................................................................................................."), CodeBundle},
		"bad gzip":    {[]byte{0x1f, 0x8b, 0, 0}, CodeBundle},
		"traversal":   {tarOf(t, index, tar.Header{Name: "../evil", Typeflag: tar.TypeReg, Size: 1}), CodePath},
		"absolute":    {tarOf(t, index, tar.Header{Name: "/etc/evil", Typeflag: tar.TypeReg, Size: 1}), CodePath},
		"symlink":     {tarOf(t, index, tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}), CodeBundle},
		"hard link":   {tarOf(t, index, tar.Header{Name: "link", Typeflag: tar.TypeLink, Linkname: "index.json"}), CodeBundle},
		"duplicate":   {tarOf(t, index, index), CodeBundle},
		"no index":    {tarOf(t, tar.Header{Name: "a/compose.yaml", Typeflag: tar.TypeReg, Size: 1}), CodeFileMissing},
		"large file":  {tarOf(t, index, tar.Header{Name: "big", Typeflag: tar.TypeReg, Size: maxBundleFile + 1}), CodeLimit},
		"empty input": {nil, CodeFileMissing},
	} {
		_, err := ReadBundle(bytes.NewReader(c.data))
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if got := codeOf(t, err); got != c.code {
			t.Errorf("%s: %s (%v), want %s", name, got, err, c.code)
		}
	}
	many := []tar.Header{index}
	for i := 0; i < MaxBundleFiles; i++ {
		many = append(many, tar.Header{Name: "f/" + string(rune('a'+i%26)) + "/" + time.Duration(i).String(), Typeflag: tar.TypeReg})
	}
	if _, err := ReadBundle(bytes.NewReader(tarOf(t, many...))); codeOf(t, err) != CodeLimit {
		t.Fatalf("too many files: %v", err)
	}
	var total []tar.Header
	total = append(total, index)
	for i := 0; i*maxBundleFile <= MaxBundleBytes; i++ {
		total = append(total, tar.Header{Name: "big" + time.Duration(i).String(), Typeflag: tar.TypeReg, Size: maxBundleFile})
	}
	if _, err := ReadBundle(bytes.NewReader(tarOf(t, total...))); codeOf(t, err) != CodeLimit {
		t.Fatalf("too large in total: %v", err)
	}
}

// The lock pins one version per app out of an index; the snapshot it
// yields checks against the lock, and a lock whose digest the index no
// longer matches is refused.
func TestLockPinsAndChecksTheSnapshot(t *testing.T) {
	src := t.TempDir()
	appDir(t, src, "hello", composeFile("hello", "0.2.0", ""), nil)
	appDir(t, src, "notes", composeFile("notes", "1.0.0", ""), nil)
	base, _, err := Build(src, BuildOptions{Known: known, Now: fixed})
	if err != nil {
		t.Fatal(err)
	}
	appDir(t, src, "hello", composeFile("hello", "0.3.0", ""), nil)
	files, _, err := Build(src, BuildOptions{Known: known, Base: base, Now: fixed})
	if err != nil {
		t.Fatal(err)
	}
	snap, lock, err := Pin(files, &Lock{Index: "../gpuworks-app-references", Apps: []LockedApp{{Name: "hello", Version: "0.2.0"}}}, known)
	if err != nil {
		t.Fatal(err)
	}
	if lock.Serial != 2 || len(lock.Apps) != 1 || lock.Apps[0].Version != "0.2.0" || len(snap) != 3 {
		t.Fatalf("lock %+v files %d", lock, len(snap))
	}
	if _, err := CheckSnapshot(snap, lock, known); err != nil {
		t.Fatal(err)
	}
	raw, err := MarshalLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseLock(raw)
	if err != nil || parsed.Apps[0].ComposeSHA256 != lock.Apps[0].ComposeSHA256 {
		t.Fatalf("lock round trip: %+v %v", parsed, err)
	}
	// Unpinned: the newest version.
	_, newest, err := Pin(files, &Lock{Apps: []LockedApp{{Name: "hello"}}}, known)
	if err != nil || newest.Apps[0].Version != "0.3.0" {
		t.Fatalf("newest: %+v %v", newest, err)
	}
	bad := *lock
	bad.Apps = []LockedApp{{Name: "hello", Version: "0.2.0", ComposeSHA256: strings.Repeat("0", 64)}}
	if _, _, err := Pin(files, &bad, known); codeOf(t, err) != CodeChecksum {
		t.Fatalf("pinned digest: %v", err)
	}
	if _, err := CheckSnapshot(snap, &bad, known); err == nil {
		t.Fatal("a snapshot checks against another digest")
	}
	if _, err := ParseLock([]byte(`{"index":"x","serial":1,"apps":[{"name":"b"},{"name":"a"}]}`)); codeOf(t, err) != CodeAppOrder {
		t.Fatalf("unsorted lock: %v", err)
	}
}
