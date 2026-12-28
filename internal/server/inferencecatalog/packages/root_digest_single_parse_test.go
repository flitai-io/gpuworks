//go:build linux

package packages

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/legacyflate"
)

func TestPackageRootDigestRejectsSameInodeLengthAndMtimeRewrite(t *testing.T) {
	for _, leaf := range []string{"manifest.yaml", "models/org/model/model.yaml", "models/org/model/README.en.md", "models/org/model/assets/serve.py"} {
		t.Run(leaf, func(t *testing.T) {
			parent, dir := packageRootFixture(t)
			fixture := durablePackageFixture(t)
			pkg, err := inferencecatalog.LoadPackage(fixture)
			if err != nil {
				t.Fatal(err)
			}
			asset := []byte("print('ready')\n")
			assetSHA := sha256.Sum256(asset)
			model := pkg.Catalog.Models[0]
			model.Specs[0].Assets = []inferencecatalog.Asset{{File: "assets/serve.py", SHA256: hex.EncodeToString(assetSHA[:]), UnpackTo: "/opt/gpuworks/serve.py"}}
			fixture["models/org/model/model.yaml"].Data, err = inferencecatalog.MarshalModelYAML(model)
			if err != nil {
				t.Fatal(err)
			}
			fixture["models/org/model/assets/serve.py"] = &fstest.MapFile{Data: asset}
			digest, _, err := PutRootContext(t.Context(), parent, fixture)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := LoadRootContext(t.Context(), parent, digest); err != nil {
				t.Fatal(err)
			}
			name := filepath.Join(dir, digest, leaf)
			before, err := os.Stat(name)
			if err != nil {
				t.Fatal(err)
			}
			original, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			replacement := bytes.Clone(original)
			// Keep semantic YAML valid so content hashing must detect the mutation.
			if leaf == "manifest.yaml" {
				replacement = bytes.Replace(replacement, []byte("2026-09-21"), []byte("2026-09-22"), 1)
			} else if leaf == "models/org/model/model.yaml" {
				replacement = bytes.Replace(replacement, []byte("Model"), []byte("Other"), 1)
			} else {
				replacement[0] ^= 1
			}
			if bytes.Equal(original, replacement) || len(original) != len(replacement) {
				t.Fatal("fixture did not preserve length")
			}
			if err := os.WriteFile(name, replacement, before.Mode().Perm()); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(name, before.ModTime(), before.ModTime()); err != nil {
				t.Fatal(err)
			}
			after, err := os.Stat(name)
			if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
				t.Fatalf("fixture identity changed: %v", err)
			}
			got, err := LoadRootContext(t.Context(), parent, digest)
			if err == nil || !reflect.DeepEqual(got, inferencecatalog.Package{}) {
				t.Fatalf("same-metadata corruption accepted: %+v/%v", got, err)
			}
			retained, err := os.ReadFile(name)
			if err != nil || !bytes.Equal(retained, replacement) {
				t.Fatalf("proof rewrote corruption: %v", err)
			}
		})
	}
}

func TestPackageRootDigestCancellationDuringArchiveReturnsNoProjection(t *testing.T) {
	parent, _ := packageRootFixture(t)
	digest, _, err := PutRootContext(t.Context(), parent, durablePackageFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	child, err := parent.OpenRoot(digest)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	archiveChecks := 0
	ctx := packageRootObservedContext{Context: base, observe: func() {
		// The cancellation adapter queries context before every operation. Detect
		// the actual archive caller, after semantic validation has completed.
		if packageDigestArchiveReading() {
			archiveChecks++
			cancel()
		}
	}}
	got, err := ValidateRootContext(ctx, child, digest)
	if archiveChecks == 0 || !errors.Is(err, context.Canceled) || !reflect.DeepEqual(got, inferencecatalog.Package{}) {
		t.Fatalf("archive cancellation=%d/%+v/%v", archiveChecks, got, err)
	}
	if _, err := child.Stat("manifest.yaml"); err != nil {
		t.Fatal("caller root closed", err)
	}
}

func packageDigestArchiveReading() bool {
	pcs := make([]uintptr, 48)
	n := runtime.Callers(2, pcs)
	frames := runtime.CallersFrames(pcs[:n])
	packing := false
	for {
		frame, more := frames.Next()
		if strings.HasSuffix(frame.Function, "inferencecatalog.LoadPackage") {
			return false
		}
		if strings.HasSuffix(frame.Function, "inferencecatalog.hashPackageTree") {
			packing = true
		}
		if !more {
			return packing
		}
	}
}

func legacyGo126DigestForFixture(t *testing.T, fixture fstest.MapFS) string {
	t.Helper()
	names := make([]string, 0, len(fixture))
	for name := range fixture {
		names = append(names, name)
	}
	sort.Strings(names)
	hash := sha256.New()
	gz := legacyflate.NewGzipWriter(hash)
	tw := tar.NewWriter(gz)
	for _, name := range names {
		data := fixture[name].Data
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), ModTime: time.Unix(0, 0).UTC(), Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func TestLegacyGo126PackageRootAndStoreCompat(t *testing.T) {
	parent, dir := packageRootFixture(t)
	fixture := durablePackageFixture(t)
	legacyDigest := legacyGo126DigestForFixture(t, fixture)

	published, err := PutRootContextForDigest(t.Context(), parent, fixture, legacyDigest, nil)
	if err != nil || !published {
		t.Fatalf("PutRootContextForDigest legacy failed: published=%v err=%v", published, err)
	}
	pkg, err := LoadRootContext(t.Context(), parent, legacyDigest)
	if err != nil || len(pkg.Catalog.Models) != 1 {
		t.Fatalf("LoadRootContext legacy failed: err=%v", err)
	}

	store, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadContext(t.Context(), legacyDigest); err != nil {
		t.Fatalf("Store.LoadContext legacy failed: %v", err)
	}
	var packed bytes.Buffer
	if err := store.PackContext(t.Context(), legacyDigest, &packed); err != nil {
		t.Fatalf("Store.PackContext legacy failed: %v", err)
	}

	// PutVerified stores under the legacy digest key too.
	store2, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if created, err := store2.PutVerified(fixture, legacyDigest); err != nil || !created {
		t.Fatalf("Store.PutVerified legacy failed: created=%v err=%v", created, err)
	}
	if _, err := store2.Load(legacyDigest); err != nil {
		t.Fatalf("Store2.Load legacy failed: %v", err)
	}

	// Tampering 1 byte in-place must still be rejected for legacy digests.
	manifestPath := filepath.Join(dir, legacyDigest, "manifest.yaml")
	original, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(original, []byte("2026-09-21"), []byte("2026-09-22"), 1)
	if err := os.WriteFile(manifestPath, tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRootContext(t.Context(), parent, legacyDigest); err == nil {
		t.Fatal("tampered legacy root accepted")
	}
	if _, err := store.LoadContext(t.Context(), legacyDigest); err == nil {
		t.Fatal("tampered legacy store load accepted")
	}
	if err := store.PackContext(t.Context(), legacyDigest, &bytes.Buffer{}); err == nil {
		t.Fatal("tampered legacy store pack accepted")
	}
}
