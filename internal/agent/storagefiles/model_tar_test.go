package storagefiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestLocalModelTarPublication(t *testing.T) {
	e := newEnv(t)
	src := filepath.Join(e.root, "qwen.tar")
	stage := proto.StorageUploadStagingRel("test", "model")
	if err := os.WriteFile(src, tarArchive(t, tarEntry{name: "model/config.json", body: "{}"}), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.UnpackModelTar(t.Context(), 1, src, stage)
	want := filepath.Join(e.root, "files", "qwen", "model")
	if err != nil || got != want {
		t.Fatalf("directory %q, %v", got, err)
	}
	if _, err = e.svc.UnpackModelTar(t.Context(), 1, src, stage); err == nil {
		t.Fatal("replaced existing directory")
	}
	if _, err = os.Stat(src); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(e.root, "bad.tar")
	if err = os.WriteFile(bad, tarArchive(t, tarEntry{name: "../bad", body: "bad"}), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = e.svc.UnpackModelTar(t.Context(), 1, bad, stage); err == nil {
		t.Fatal("accepted invalid tar")
	}
	if _, err = os.Stat(filepath.Join(e.root, "files", "bad")); !os.IsNotExist(err) {
		t.Fatalf("published failed extraction: %v", err)
	}
	if _, err = e.svc.UnpackModelTar(t.Context(), 1, filepath.Join(e.outside, "sample.tar"), stage); err == nil {
		t.Fatal("read outside storage")
	}
}

func TestLocalModelTarRefusesChangedRoot(t *testing.T) {
	e := newEnv(t)
	src := e.path("model.tar")
	if err := os.WriteFile(src, tarArchive(t, tarEntry{name: "config.json", body: "new"}), 0600); err != nil {
		t.Fatal(err)
	}
	// Storage is reassigned while the extractor determines its space budget.
	e.availFn = func(string) (int64, error) { e.r.Dir = e.outside; return e.avail, nil }
	got, err := e.svc.UnpackModelTar(t.Context(), 1, src, proto.StorageUploadStagingRel("test", "switch"))
	if got != "" || err == nil || !strings.Contains(err.Error(), "root changed") {
		t.Fatalf("path %q, error %v", got, err)
	}
	for _, root := range []string{e.root, e.outside} {
		if _, err := os.Stat(filepath.Join(root, "files", "model")); !os.IsNotExist(err) {
			t.Fatalf("destination under %s: %v", root, err)
		}
	}
}
