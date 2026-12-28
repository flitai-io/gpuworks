package inferencecatalog

import (
	"bytes"
	"errors"
	"io/fs"
	"reflect"
	"testing"
	"testing/fstest"
)

type packageDigestReadFS struct {
	fs.FS
	reads  map[string]int
	failAt map[string]int
}

func (f *packageDigestReadFS) ReadFile(name string) ([]byte, error) {
	f.reads[name]++
	if f.failAt[name] == f.reads[name] {
		return nil, fs.ErrPermission
	}
	return fs.ReadFile(f.FS, name)
}

func TestPackageDigestLoadsSemanticCatalogOnce(t *testing.T) {
	fixture := packageFixture(t)
	// The digest is of the package tree as published, so the projection beside it
	// is the tolerant one the packer validates.
	expected, _, err := LoadPackageTolerant(fixture)
	if err != nil {
		t.Fatal(err)
	}
	separate, err := PackageDigest(fixture)
	if err != nil || !isLowerHexSHA256(separate) {
		t.Fatalf("package digest %q invalid: %v", separate, err)
	}
	// Packing and unpacking into a fresh filesystem must preserve the canonical digest.
	var archive bytes.Buffer
	if err := PackPackage(&archive, fixture); err != nil {
		t.Fatal(err)
	}
	unpacked, err := ReadPackageArchive(bytes.NewReader(archive.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if roundTrip, err := PackageDigest(unpacked.FS); err != nil || roundTrip != separate {
		t.Fatalf("round-trip digest=%q want=%q err=%v", roundTrip, separate, err)
	}

	input := &packageDigestReadFS{FS: fixture, reads: map[string]int{}, failAt: map[string]int{}}
	got, digest, err := LoadPackageDigest(input)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expected) || digest != separate {
		t.Fatalf("projection or canonical digest changed: %+v digest=%s", got, digest)
	}
	if count := input.reads["models/org/model/model.yaml"]; count != 2 {
		t.Fatalf("model YAML read %d times; require one semantic validation plus one tree hash read (2)", count)
	}
}

func TestVerifyPackageDigestCanonicalAndLegacyGo126(t *testing.T) {
	fixture := packageFixture(t)
	canonical, err := PackageDigest(fixture)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := hashLegacyGo126Package(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if canonical == legacy {
		t.Fatal("canonical v2 digest must differ from legacy gzip digest")
	}

	// Canonical fast path reads model.yaml only twice (no legacy compression fallback).
	fastFS := &packageDigestReadFS{FS: fixture, reads: map[string]int{}, failAt: map[string]int{}}
	pkg, matched, err := LoadAndVerifyPackageDigest(fastFS, canonical)
	if err != nil || matched != canonical || len(pkg.Catalog.Models) != 1 {
		t.Fatalf("canonical verify failed: matched=%q err=%v", matched, err)
	}
	if fastFS.reads["models/org/model/model.yaml"] != 2 {
		t.Fatalf("canonical fast path read model.yaml %d times, want 2", fastFS.reads["models/org/model/model.yaml"])
	}

	// Legacy Go 1.26 digest verifies cleanly across Go versions.
	pkg, matched, err = LoadAndVerifyPackageDigest(fixture, legacy)
	if err != nil || matched != legacy || len(pkg.Catalog.Models) != 1 {
		t.Fatalf("legacy Go 1.26 verify failed: matched=%q err=%v", matched, err)
	}

	// Any single-byte mutation must be rejected against both canonical and legacy digests.
	tampered := fstest.MapFS{}
	for name, file := range fixture {
		data := bytes.Clone(file.Data)
		if name == "manifest.yaml" {
			mutated := bytes.Replace(data, []byte("2026-08-31"), []byte("2026-09-01"), 1)
			if bytes.Equal(mutated, data) {
				t.Fatal("fixture manifest tamper was a no-op")
			}
			data = mutated
		}
		tampered[name] = &fstest.MapFile{Data: data, Mode: file.Mode}
	}
	for label, target := range map[string]string{"canonical": canonical, "legacy-go126": legacy} {
		got, matched, err := LoadAndVerifyPackageDigest(tampered, target)
		if !errors.Is(err, ErrPackageDigestMismatch) || matched != "" || !reflect.DeepEqual(got, Package{}) {
			t.Fatalf("%s tamper accepted: matched=%q pkg=%+v err=%v", label, matched, got, err)
		}
	}

	// I/O errors during legacy fallback must propagate instead of looking like a mismatch.
	failLegacyFS := &packageDigestReadFS{
		FS:     fixture,
		reads:  map[string]int{},
		failAt: map[string]int{"models/org/model/model.yaml": 3},
	}
	got, matched, err := LoadAndVerifyPackageDigest(failLegacyFS, legacy)
	if !errors.Is(err, fs.ErrPermission) || matched != "" || !reflect.DeepEqual(got, Package{}) {
		t.Fatalf("legacy fallback I/O error lost: matched=%q err=%v", matched, err)
	}
}

func TestPackageDigestGoldenCrossToolchain(t *testing.T) {
	// Fixed synthetic package with pinned canonical (v2) and legacy Go 1.26 digests.
	// Running this test under Go 1.26 and Go 1.27+ proves identical output across toolchains.
	fixture := packageFixture(t)
	const (
		wantCanonical = "c8225bc36eab12eb9755d5a5755751cb5b07f1818293695498a5bbd3c10ed6ee"
	)
	gotCanonical, err := PackageDigest(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if gotCanonical != wantCanonical {
		t.Fatalf("canonical digest=%s, want %s", gotCanonical, wantCanonical)
	}
	legacy, err := hashLegacyGo126Package(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if matched, err := VerifyPackageDigest(fixture, legacy); err != nil || matched != legacy {
		t.Fatalf("legacy verify failed: matched=%q err=%v", matched, err)
	}
}

func TestLoadPackageDigestFailureReturnsNoProjection(t *testing.T) {
	for _, tc := range []struct {
		name, leaf        string
		read              int
		badYAML, badAsset bool
	}{
		{name: "semantic-invalid", badYAML: true}, {name: "asset-invalid", badAsset: true},
		{name: "semantic-read-denied", leaf: "models/org/model/model.yaml", read: 1},
		{name: "archive-read-denied", leaf: "models/org/model/model.yaml", read: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := packageFixture(t)
			if tc.badYAML {
				// Not a manifest at all: a tolerant load skips what it cannot
				// read inside a package, never a package it cannot identify.
				fixture["manifest.yaml"].Data = []byte("schema_version: [\n")
			}
			if tc.badAsset {
				fixture["models/org/model/assets/serve.py"].Data = []byte("tampered asset\n")
			}
			input := &packageDigestReadFS{FS: fixture, reads: map[string]int{}, failAt: map[string]int{tc.leaf: tc.read}}
			got, digest, err := LoadPackageDigest(input)
			if err == nil || digest != "" || !reflect.DeepEqual(got, Package{}) {
				t.Fatalf("failure exposed projection/digest: %+v/%s/%v", got, digest, err)
			}
			if tc.read != 0 && !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("read failure identity lost: %v", err)
			}
		})
	}
}

func TestValidatedPackFailureReturnsNoProjection(t *testing.T) {
	got, err := packPackage(packageDigestRejectWriter{}, packageFixture(t))
	if !errors.Is(err, fs.ErrPermission) || !reflect.DeepEqual(got, Package{}) {
		t.Fatalf("archive write failure exposed projection: %+v/%v", got, err)
	}
}

type packageDigestRejectWriter struct{}

func (packageDigestRejectWriter) Write([]byte) (int, error) { return 0, fs.ErrPermission }
