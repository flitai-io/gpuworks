//go:build linux && dqlite

package materials

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"sort"
	"testing"
	"testing/fstest"
	"time"

	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/legacyflate"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/packages"
)

func TestInstallFetchedPackageAcceptsLegacyGo126DigestAndRejectsTamper(t *testing.T) {
	asset := []byte("print('ok')\n")
	assetSHA := sha256.Sum256(asset)
	catalog := inferencecatalog.FlatCatalog{
		Models: []inferencecatalog.InferenceModel{{
			ModelID:      "org/legacy-model",
			Source:       "user",
			DisplayTitle: "Legacy Model",
			Specs: []inferencecatalog.InferenceSpec{{
				Name: "default", Engine: "vllm", Image: "vllm/vllm-openai:latest",
				Weights: inferencecatalog.Weights{Quantization: "bf16", Sources: []inferencecatalog.WeightSource{{Provider: "huggingface", RepoID: "org/legacy-model"}}},
				GPUs:    inferencecatalog.GPUSelector{Vendor: "nvidia", CC: ">=8.0"},
				Assets:  []inferencecatalog.Asset{{File: "assets/serve.py", SHA256: hex.EncodeToString(assetSHA[:]), UnpackTo: "/opt/gpuworks/serve.py"}},
			}},
		}},
	}
	tree, err := inferencecatalog.BuildPackageFS("2026-09-21T00:00:00Z", catalog, map[string][]byte{
		"models/org/legacy-model/assets/serve.py": asset,
	})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	if err := fs.WalkDir(tree, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." || entry.IsDir() {
			return err
		}
		names = append(names, name)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sort.Strings(names)
	var legacyArchive bytes.Buffer
	gz := legacyflate.NewGzipWriter(&legacyArchive)
	tw := tar.NewWriter(gz)
	for _, name := range names {
		data, err := fs.ReadFile(tree, name)
		if err != nil {
			t.Fatal(err)
		}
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
	sum := sha256.Sum256(legacyArchive.Bytes())
	legacyDigest := hex.EncodeToString(sum[:])

	// Pack with current stdlib gzip (which differs under Go 1.27+) and install under legacyDigest.
	var wireArchive bytes.Buffer
	if err := inferencecatalog.PackPackage(&wireArchive, tree); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	if err := InstallFetchedPackage(t.Context(), dataDir, legacyDigest, bytes.NewReader(wireArchive.Bytes())); err != nil {
		t.Fatalf("InstallFetchedPackage legacy failed: %v", err)
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	catDir, err := root.OpenRoot("catalog-packages")
	if err != nil {
		t.Fatal(err)
	}
	defer catDir.Close()
	if _, err := packages.LoadRootContext(t.Context(), catDir, legacyDigest); err != nil {
		t.Fatalf("LoadRootContext installed legacy package failed: %v", err)
	}

	// A modified package must be rejected for legacyDigest.
	tampered := fstest.MapFS{}
	for _, name := range names {
		data, err := fs.ReadFile(tree, name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "manifest.yaml" {
			data = bytes.Replace(data, []byte("2026-09-21"), []byte("2026-09-22"), 1)
		}
		tampered[name] = &fstest.MapFile{Data: data, Mode: 0o644}
	}
	var badWire bytes.Buffer
	if err := inferencecatalog.PackPackage(&badWire, tampered); err != nil {
		t.Fatal(err)
	}
	if err := InstallFetchedPackage(t.Context(), t.TempDir(), legacyDigest, bytes.NewReader(badWire.Bytes())); err == nil {
		t.Fatal("tampered package accepted for legacy digest")
	}
}
