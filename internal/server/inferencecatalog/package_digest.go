package inferencecatalog

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"time"

	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/legacyflate"
	"gpuworks.ai/gpuworks/pkg/catalogasset"
)

// canonicalPackageDigestPrefix domain-separates the canonical uncompressed tree
// digest from raw file hashes and historical Go 1.26 gzip-archive digests.
const canonicalPackageDigestPrefix = "gpuworks-inference-catalog-package-v2\n"

// ErrPackageDigestMismatch is wrapped by digest verification failures when a
// semantically valid package tree does not match the expected digest.
var ErrPackageDigestMismatch = errors.New("catalog package content digest mismatch")

// PackageDigest identifies a validated catalog package by its canonical
// uncompressed file tree, independent of gzip/flate encoder output across Go
// toolchains.
func PackageDigest(fsys fs.FS) (string, error) {
	_, digest, err := LoadPackageDigest(fsys)
	return digest, err
}

// LoadPackageDigest returns the validated projection and canonical tree digest
// after one semantic validation and one deterministic file-tree hash pass.
// The projection is the tolerant one PackPackage validates: a stored official
// package may hold specs this build skips, and it is digested as published.
// Failure returns neither a projection nor a digest. Mutable filesystem callers
// must retain their directory ownership and content checks around this read.
func LoadPackageDigest(fsys fs.FS) (Package, string, error) {
	pkg, _, err := loadPackage(fsys, true)
	if err != nil {
		return Package{}, "", err
	}
	digest, err := hashPackageTree(fsys)
	if err != nil {
		return Package{}, "", err
	}
	return pkg, digest, nil
}

// VerifyPackageDigest verifies that fsys validates and matches expected under
// either the canonical uncompressed tree digest or the legacy Go 1.26
// gzip-tar digest used by previously stored packages and signed indices.
func VerifyPackageDigest(fsys fs.FS, expected string) (string, error) {
	_, matched, err := LoadAndVerifyPackageDigest(fsys, expected)
	return matched, err
}

// LoadAndVerifyPackageDigest returns the validated projection when fsys matches
// expected under the canonical uncompressed tree digest or, for pre-existing
// packages created before canonical tree hashing, the legacy Go 1.26 gzip-tar
// digest. Any mismatch or read error returns an empty Package.
func LoadAndVerifyPackageDigest(fsys fs.FS, expected string) (Package, string, error) {
	pkg, actual, err := LoadPackageDigest(fsys)
	if err != nil {
		return Package{}, "", err
	}
	if actual == expected {
		return pkg, actual, nil
	}
	if isLowerHexSHA256(expected) {
		legacy, legacyErr := hashLegacyGo126Package(fsys)
		if legacyErr != nil {
			return Package{}, "", legacyErr
		}
		if legacy == expected {
			return pkg, legacy, nil
		}
	}
	return Package{}, "", fmt.Errorf("catalog package %s content digest is %s: %w", expected, actual, ErrPackageDigestMismatch)
}

func collectPackageFiles(fsys fs.FS) ([]string, error) {
	var files []string
	if err := fs.WalkDir(fsys, ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if name == "." || entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("inference catalog package contains non-regular file %s", name)
		}
		files = append(files, name)
		return nil
	}); err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// hashPackageTree hashes the sorted normalized relative paths and exact byte
// contents of fsys without invoking compression or tar serialization.
func hashPackageTree(fsys fs.FS) (string, error) {
	files, err := collectPackageFiles(fsys)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, _ = hash.Write([]byte(canonicalPackageDigestPrefix))
	var lenBuf [8]byte
	var expanded int64
	for _, name := range files {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return "", fmt.Errorf("read package file %s: %w", name, err)
		}
		expanded += int64(len(data))
		if expanded > 64<<20 {
			return "", errors.New("inference catalog package expands beyond 64 MiB")
		}
		binary.BigEndian.PutUint32(lenBuf[:4], uint32(len(name)))
		_, _ = hash.Write(lenBuf[:4])
		_, _ = hash.Write([]byte(name))
		binary.BigEndian.PutUint64(lenBuf[:8], uint64(len(data)))
		_, _ = hash.Write(lenBuf[:8])
		_, _ = hash.Write(data)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// hashLegacyGo126Package reproduces the historical Go 1.26 digest (SHA-256 of
// deterministic PAX tar compressed with Go 1.26 default-level-6 gzip) so
// pre-existing on-disk packages, join caches, backups, and signed indices
// verify identically across Go toolchain upgrades.
func hashLegacyGo126Package(fsys fs.FS) (string, error) {
	files, err := collectPackageFiles(fsys)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	counted := &countingWriter{writer: hash}
	gz := legacyflate.NewGzipWriter(counted)
	tarWriter := tar.NewWriter(gz)
	for _, name := range files {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return "", fmt.Errorf("read package file %s: %w", name, err)
		}
		header := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), ModTime: time.Unix(0, 0).UTC(), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
		if err := tarWriter.WriteHeader(header); err != nil {
			return "", fmt.Errorf("write package header %s: %w", name, err)
		}
		if _, err := tarWriter.Write(data); err != nil {
			return "", fmt.Errorf("write package file %s: %w", name, err)
		}
	}
	if err := tarWriter.Close(); err != nil {
		return "", fmt.Errorf("close inference catalog tar: %w", err)
	}
	if err := gz.Close(); err != nil {
		return "", fmt.Errorf("close inference catalog gzip: %w", err)
	}
	if counted.bytes > catalogasset.MaxPackageBytes {
		return "", fmt.Errorf("compressed inference catalog package is %d bytes, limit is %d", counted.bytes, catalogasset.MaxPackageBytes)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func isLowerHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
