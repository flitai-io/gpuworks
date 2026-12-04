package imagecatalog

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog/manifest"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestCatalogSyncResolvesOmniBySelectedImage(t *testing.T) {
	st, err := store.Open("file:catalog_omni?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	dir := t.TempDir()
	open := func() *ActiveManifest {
		t.Helper()
		active, err := OpenActiveManifest(dir, st)
		if err != nil {
			t.Fatal(err)
		}
		return active
	}
	active := open()
	seed, err := Seed()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SyncSeed(st); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordImageCatalogImport(seed.CatalogVersion, false); err != nil {
		t.Fatal(err)
	}
	const builtin = "gpuworks/gpuworks-runner:cuda13.0-vllm0.30.0-r4"
	if v := active.Version(builtin); v == nil || v.VLLMOmni == nil || *v.VLLMOmni {
		t.Fatal("missing plain image declaration from seed")
	}

	const ref = "example/runner:r5"
	digest := "sha256:" + strings.Repeat("a", 64)
	check := func(file *ActiveManifest, support *bool) {
		t.Helper()
		for _, selected := range []string{ref, "docker.io/" + ref, "mirror.example:5000/team/run:r5", "mirror.example:5000/team/run@" + digest, "mirror.example:5000/team/run:r5@" + digest} {
			v := file.Version(selected)
			if v == nil || (v.VLLMOmni == nil) != (support == nil) || v.VLLMOmni != nil && *v.VLLMOmni != *support {
				t.Fatalf("%s: unexpected declaration", selected)
			}
		}
		if file.Version("private.example/team/run@"+digest) != nil || file.Version(builtin) != nil {
			t.Fatal("manifest lookup used an undeclared source or superseded seed")
		}
	}

	// Uploads may reuse an operator-chosen catalog_version. Each successful
	// import replaces the complete declaration, including one that drops it.
	for _, support := range []*bool{new(true), new(false), nil} {
		v := manifest.ManifestVersion{ImageRef: ref, RegistrySources: []string{"mirror.example:5000/team/run:r5"}, RegistryDigest: digest, VLLMOmni: support}
		m := manifest.Manifest{SchemaVersion: manifest.RunnerSchema, CatalogVersion: "custom/r5", Series: []manifest.ManifestSeries{{
			Name: "runner", Engine: "vllm", Purpose: "inference", Versions: []manifest.ManifestVersion{v},
		}}}
		body, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := active.Import(st, body, true); err != nil {
			t.Fatal(err)
		}
		check(active, support)
		active = open()
		check(active, support)
		if _, err := active.Import(st, []byte("{"), true); !errors.Is(err, ErrManifestInvalid) {
			t.Fatalf("invalid catalog: %v", err)
		}
		check(open(), support)
	}
	// If the destination cannot be replaced, reject the upload before its
	// different set of image rows is reconciled.
	state, err := st.OfficialCatalogState()
	if err != nil {
		t.Fatal(err)
	}
	state.ImageCatalogVersion = "unwritable"
	if err := os.Mkdir(active.path(state), 0700); err != nil {
		t.Fatal(err)
	}
	blocked := []byte(`{"schema_version":6,"catalog_version":"unwritable","series":[{"name":"runner","engine":"vllm","purpose":"inference","versions":[{"image_ref":"new/image:r5"}]}]}`)
	if _, err := active.Import(st, blocked, true); err == nil {
		t.Fatal("destination failure was accepted")
	}
	if _, err := st.ImageByRef("new/image:r5"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("failed upload changed the catalog rows: %v", err)
	}
	check(open(), nil)
	// A catalog imported on another member or before file retention began
	// cannot borrow evidence for the same tag from the embedded catalog.
	if err := st.RecordImageCatalogImport("another-site-version", true); err != nil {
		t.Fatal(err)
	}
	if open().Version(builtin) != nil || active.Version(ref) != nil {
		t.Fatal("unavailable active file must leave capability unknown")
	}
}
