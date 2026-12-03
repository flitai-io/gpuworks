package appindex

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// A bundle is a repository's files in one tar (optionally gzip-compressed):
// index.json at its root and the files it lists, as `tar -C <index dir> -czf
// apps-index.tar.gz .` writes them. An administrator uploads one for a site
// that cannot reach the official repository.

// Limits of a bundle.
const (
	MaxBundleBytes = 64 << 20 // uncompressed, every file together
	MaxBundleFiles = 4096
	maxBundleFile  = MaxIndexBytes
)

// ReadBundle reads a bundle into memory: regular files and directories only,
// each at a clean relative path, within the limits. It does not parse the
// index; ParseFiles does.
func ReadBundle(r io.Reader) (MemFS, error) {
	br := bufio.NewReader(r)
	magic, _ := br.Peek(2)
	var src io.Reader = br
	if len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, fail(CodeBundle, "the bundle is not a readable gzip: "+err.Error(), "reason", "gzip", "path", "")
		}
		defer gz.Close()
		src = gz
	}
	tr := tar.NewReader(src)
	out := MemFS{}
	var total int64
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fail(CodeBundle, "the bundle is not a readable tar: "+err.Error(), "reason", "tar", "path", "")
		}
		name := strings.TrimPrefix(h.Name, "./")
		name = strings.TrimSuffix(name, "/")
		if name == "" || name == "." {
			continue
		}
		if err := bundlePath(name); err != nil {
			return nil, err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			continue
		case tar.TypeReg:
		default:
			return nil, fail(CodeBundle, name+" is not a regular file or directory", "reason", "not_regular", "path", name)
		}
		if _, dup := out[name]; dup {
			return nil, fail(CodeBundle, name+" is in the bundle twice", "reason", "duplicate", "path", name)
		}
		if len(out) >= MaxBundleFiles {
			return nil, fail(CodeLimit, "the bundle holds more than "+strconv.Itoa(MaxBundleFiles)+" files", "what", "bundle_files", "max", strconv.Itoa(MaxBundleFiles))
		}
		if h.Size > maxBundleFile {
			return nil, fail(CodeLimit, name+" is larger than "+strconv.Itoa(maxBundleFile)+" bytes", "what", "file_bytes", "max", strconv.Itoa(maxBundleFile))
		}
		total += h.Size
		if total > MaxBundleBytes {
			return nil, fail(CodeLimit, "the bundle is larger than "+strconv.Itoa(MaxBundleBytes)+" bytes", "what", "bundle_bytes", "max", strconv.Itoa(MaxBundleBytes))
		}
		data, err := io.ReadAll(io.LimitReader(tr, h.Size+1))
		if err != nil || int64(len(data)) != h.Size {
			return nil, fail(CodeBundle, name+" is truncated", "reason", "truncated", "path", name)
		}
		out[name] = data
	}
	if _, ok := out[FileName]; !ok {
		return nil, fail(CodeFileMissing, "the bundle has no index.json at its root", "path", FileName)
	}
	return out, nil
}

// bundlePath refuses a member path a bundle must not hold (CleanPath, with
// index.json allowed).
func bundlePath(name string) error {
	if name == FileName {
		return nil
	}
	if err := CleanPath(name); err != nil {
		return err
	}
	return nil
}

// ParseFiles parses the index.json of files and verifies every file it
// lists against known accelerator vendors (Verify).
func ParseFiles(files fs.FS, known []string) (*Index, error) {
	data, err := fs.ReadFile(files, FileName)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fail(CodeFileMissing, "no index.json", "path", FileName)
	}
	if err != nil {
		return nil, err
	}
	x, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if err := Verify(x, files, known); err != nil {
		return nil, err
	}
	return x, nil
}

// WriteBundle writes files as a gzip-compressed bundle, in path order, with
// fixed times and owners so the same files give the same bytes.
func WriteBundle(w io.Writer, files MemFS) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	dirs := map[string]bool{}
	epoch := time.Unix(0, 0).UTC()
	for _, name := range names {
		for dir := path.Dir(name); dir != "." && !dirs[dir]; dir = path.Dir(dir) {
			dirs[dir] = true
		}
	}
	var dirList []string
	for d := range dirs {
		dirList = append(dirList, d)
	}
	sort.Strings(dirList)
	for _, d := range dirList {
		if err := tw.WriteHeader(&tar.Header{Name: d + "/", Typeflag: tar.TypeDir, Mode: 0o755, ModTime: epoch, Format: tar.FormatPAX}); err != nil {
			return err
		}
	}
	for _, name := range names {
		data := files[name]
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data)), ModTime: epoch, Format: tar.FormatPAX}); err != nil {
			return err
		}
		if _, err := tw.Write(data); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// MemFS is files in memory by slash-separated path; it is an fs.FS.
type MemFS map[string][]byte

// Open opens a file; a path that is a prefix of files opens as a
// directory.
func (m MemFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if data, ok := m[name]; ok {
		return &memFile{name: path.Base(name), r: bytes.NewReader(data), size: int64(len(data))}, nil
	}
	prefix := name + "/"
	if name == "." {
		prefix = ""
	}
	for p := range m {
		if strings.HasPrefix(p, prefix) {
			return &memFile{name: path.Base(name), dir: true}, nil
		}
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

type memFile struct {
	name string
	r    *bytes.Reader
	size int64
	dir  bool
}

func (f *memFile) Stat() (fs.FileInfo, error) { return memInfo{f}, nil }
func (f *memFile) Read(b []byte) (int, error) {
	if f.dir {
		return 0, &fs.PathError{Op: "read", Path: f.name, Err: fs.ErrInvalid}
	}
	return f.r.Read(b)
}
func (f *memFile) Close() error { return nil }

type memInfo struct{ f *memFile }

func (i memInfo) Name() string { return i.f.name }
func (i memInfo) Size() int64  { return i.f.size }
func (i memInfo) Mode() fs.FileMode {
	if i.f.dir {
		return fs.ModeDir | 0o555
	}
	return 0o444
}
func (i memInfo) ModTime() time.Time { return time.Time{} }
func (i memInfo) IsDir() bool        { return i.f.dir }
func (i memInfo) Sys() any           { return nil }
