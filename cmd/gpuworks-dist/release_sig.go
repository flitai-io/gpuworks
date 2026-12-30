package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/server/distribution"
)

func parseReleaseSigModTime(builtAt string) time.Time {
	if s := strings.TrimSpace(builtAt); s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UTC()
		}
	}
	return time.Unix(0, 0).UTC()
}

// signArchivesCommand injects RELEASE.sig into every release archive in -dist
// in place using the exact same deterministic signing logic as assemble, so
// GitHub Release archives and distribution mirror archives are byte-for-byte
// identical.
func signArchivesCommand(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("sign-archives", flag.ContinueOnError)
	var distDir, releaseID, edition, prefix, builtAt, keyID, keyEnv string
	fs.StringVar(&distDir, "dist", "dist", "directory holding <prefix>-<id>-<os>-<arch>.tar.gz")
	fs.StringVar(&releaseID, "release-id", "", "expected release id (default: the one the archive names carry)")
	fs.StringVar(&edition, "edition", "", "edition name (default: community, written as empty)")
	fs.StringVar(&prefix, "prefix", defaultArchivePrefix, "release archive name prefix")
	fs.StringVar(&builtAt, "built-at", os.Getenv("GPUWORKS_BUILT_AT"), "build time (RFC3339) for deterministic tar mtime")
	fs.StringVar(&keyID, "key-id", envOr("GPUWORKS_DIST_SIGNING_KEY_ID", "gpuworks-dist-1"), "signing key id")
	fs.StringVar(&keyEnv, "key-env", "GPUWORKS_DIST_SIGNING_KEY", "environment variable holding the base64 ed25519 seed")
	if err := fs.Parse(args); err != nil {
		return err
	}
	edition = strings.TrimSpace(edition)
	if edition == distribution.EditionCommunity {
		edition = ""
	}
	if !distribution.ValidEdition(edition) {
		return fmt.Errorf("-edition %q is not an edition name", edition)
	}
	if _, err := archivePrefix(prefix); err != nil {
		return err
	}
	key, err := distribution.PrivateKeyFromSeed(os.Getenv(keyEnv))
	if err != nil {
		return fmt.Errorf("$%s: %w", keyEnv, err)
	}
	archives, id, err := findArchives(distDir, prefix, releaseID)
	if err != nil {
		return err
	}
	modTime := parseReleaseSigModTime(builtAt)
	for _, archive := range archives {
		full := filepath.Join(distDir, archive.name)
		raw, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		signed, err := embedReleaseSignature(raw, id, edition, archive.os, archive.arch, keyID, key, modTime)
		if err != nil {
			return fmt.Errorf("%s: %w", archive.name, err)
		}
		tmp := full + ".signing"
		if err := os.WriteFile(tmp, signed, 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, full); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	fmt.Fprintf(stdout, "signed %d release archive(s) for %s in %s\n", len(archives), id, distDir)
	return nil
}

var signedReleaseBinaries = map[string]bool{
	"gpuworks":        true,
	"gpuworks-dqlite": true,
}

// embedReleaseSignature adds a signed RELEASE.sig member to a release .tar.gz
// archive, covering every packaged executable (gpuworks and optional
// gpuworks-dqlite). Non-gzip placeholder bytes used by fixture tests are
// returned unchanged.
func embedReleaseSignature(raw []byte, releaseID, edition, goos, goarch, keyID string, key ed25519.PrivateKey, modTime time.Time) ([]byte, error) {
	if len(raw) < 2 || raw[0] != 0x1f || raw[1] != 0x8b {
		return raw, nil
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("read release archive gzip: %w", err)
	}
	defer gz.Close()

	type member struct {
		hdr  tar.Header
		body []byte
	}
	var members []member
	files := map[string]string{}
	rootPrefix := ""
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read release archive tar: %w", err)
		}
		var body []byte
		if hdr.Typeflag == tar.TypeReg {
			body, err = io.ReadAll(tr)
			if err != nil {
				return nil, fmt.Errorf("read %s from release archive: %w", hdr.Name, err)
			}
			base := path.Base(hdr.Name)
			if base == distribution.ReleaseSignatureFile {
				continue
			}
			if signedReleaseBinaries[base] {
				sum := sha256.Sum256(body)
				files[base] = hex.EncodeToString(sum[:])
				if dir := path.Dir(strings.TrimPrefix(hdr.Name, "./")); dir != "." && dir != "" && rootPrefix == "" {
					rootPrefix = dir
				}
			}
		}
		members = append(members, member{hdr: *hdr, body: body})
	}
	if files["gpuworks"] == "" {
		// Fixture tar archives without a gpuworks binary stay untouched.
		return raw, nil
	}
	sigBytes, err := distribution.SealReleaseSignature(distribution.ReleaseSignature{
		Schema:    distribution.ReleaseSignatureSchema,
		ReleaseID: releaseID,
		Edition:   edition,
		OS:        goos,
		Arch:      goarch,
		Files:     files,
	}, keyID, key)
	if err != nil {
		return nil, fmt.Errorf("sign release archive: %w", err)
	}
	sigPath := distribution.ReleaseSignatureFile
	if rootPrefix != "" {
		sigPath = path.Join(rootPrefix, distribution.ReleaseSignatureFile)
	}
	var out bytes.Buffer
	gw := gzip.NewWriter(&out)
	tw := tar.NewWriter(gw)
	for _, m := range members {
		hdr := m.hdr
		if err := tw.WriteHeader(&hdr); err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeReg && len(m.body) > 0 {
			if _, err := tw.Write(m.body); err != nil {
				return nil, err
			}
		}
	}
	if modTime.IsZero() {
		modTime = time.Unix(0, 0).UTC()
	}
	if err := tw.WriteHeader(&tar.Header{
		Name:     sigPath,
		Mode:     0o644,
		Size:     int64(len(sigBytes)),
		ModTime:  modTime,
		Typeflag: tar.TypeReg,
	}); err != nil {
		return nil, err
	}
	if _, err := tw.Write(sigBytes); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
