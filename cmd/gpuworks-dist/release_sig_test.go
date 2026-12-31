package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/distribution"
)

func TestAssembleEmbedsVerifiableReleaseSignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	binBytes := []byte("fake-gpuworks-elf-bytes")
	helperBytes := []byte("fake-dqlite-helper-bytes")

	var rawArchive bytes.Buffer
	gw := gzip.NewWriter(&rawArchive)
	tw := tar.NewWriter(gw)
	for name, body := range map[string][]byte{
		"gpuworks-v26.13.0-linux-amd64/gpuworks":        binBytes,
		"gpuworks-v26.13.0-linux-amd64/gpuworks-dqlite": helperBytes,
	} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}

	dist := t.TempDir()
	archiveName := "gpuworks-v26.13.0-linux-amd64.tar.gz"
	if err := os.WriteFile(filepath.Join(dist, archiveName), rawArchive.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(t.TempDir(), "tree")
	in := realInput(t, dist)
	in.OutDir = outDir
	in.KeyID = "test-key"
	in.Key = priv
	in.PublishedAt = time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)

	idx, err := assemble(in)
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	if len(idx.Server.Files) != 1 {
		t.Fatalf("files = %d, want 1", len(idx.Server.Files))
	}
	published := readTree(t, outDir, idx.Server.Files[0].File.Path)
	publishedSum := sha256.Sum256(published)
	if hex.EncodeToString(publishedSum[:]) != idx.Server.Files[0].File.SHA256 {
		t.Fatal("index SHA256 must match the signed archive")
	}

	gz, err := gzip.NewReader(bytes.NewReader(published))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var sigRaw []byte
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(hdr.Name) == distribution.ReleaseSignatureFile {
			sigRaw, err = io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(sigRaw) == 0 {
		t.Fatal("RELEASE.sig was not embedded in published archive")
	}
	sig, keyID, err := distribution.OpenReleaseSignature(sigRaw, distribution.Keys{"test-key": pub})
	if err != nil {
		t.Fatalf("OpenReleaseSignature: %v", err)
	}
	binSum := sha256.Sum256(binBytes)
	helperSum := sha256.Sum256(helperBytes)
	if keyID != "test-key" || sig.ReleaseID != "v26.13.0" || sig.OS != "linux" || sig.Arch != "amd64" {
		t.Fatalf("unexpected signature metadata: %+v", sig)
	}
	if sig.Files["gpuworks"] != hex.EncodeToString(binSum[:]) || sig.Files["gpuworks-dqlite"] != hex.EncodeToString(helperSum[:]) {
		t.Fatalf("unexpected signed digests: %+v", sig.Files)
	}

	// sign-archives must produce byte-for-byte identical output to assemble
	// for the same built-at timestamp and signing key (GitHub Release parity).
	t.Setenv("GPUWORKS_DIST_SIGNING_KEY", base64.StdEncoding.EncodeToString(priv.Seed()))
	t.Setenv("GPUWORKS_DIST_SIGNING_KEY_ID", "test-key")
	var signOut bytes.Buffer
	if err := signArchivesCommand([]string{"-dist", dist, "-built-at", in.BuiltAt}, &signOut); err != nil {
		t.Fatalf("signArchivesCommand: %v", err)
	}
	ghArchive, err := os.ReadFile(filepath.Join(dist, archiveName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ghArchive, published) {
		t.Fatalf("sign-archives output differs from assemble output (%d vs %d bytes)", len(ghArchive), len(published))
	}
}
