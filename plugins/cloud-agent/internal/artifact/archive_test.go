package artifact

import (
	"context"
	"errors"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"io"
	"os"
	"path/filepath"
	"testing"
)

type fixtureSource struct {
	files []cubesandbox.File
	data  map[string][]byte
	fail  string
	reads int
}

func (f *fixtureSource) Files(context.Context, cubesandbox.Scope, string, string) ([]cubesandbox.File, error) {
	return f.files, nil
}
func (f *fixtureSource) ReadFile(_ context.Context, _ cubesandbox.Scope, _ string, path string) ([]byte, error) {
	f.reads++
	if path == f.fail {
		return nil, errors.New("sandbox disconnected during read")
	}
	return f.data[path], nil
}
func fixture() *fixtureSource {
	return &fixtureSource{files: []cubesandbox.File{{Path: "/workspace/result.txt", Name: "result.txt", Size: 6}}, data: map[string][]byte{"/workspace/result.txt": []byte("result")}}
}
func TestArchiveRemainsDownloadableWithoutSandbox(t *testing.T) {
	m := Manager{Root: t.TempDir()}
	scope := cubesandbox.Scope{OwnerID: "owner", WorkspaceID: "workspace"}
	source := fixture()
	manifest, e := m.Capture(context.Background(), scope, "task", "sandbox", source)
	if e != nil {
		t.Fatal(e)
	}
	if len(manifest.Files) != 1 || manifest.Files[0].SHA256 == "" {
		t.Fatal("missing checksum receipt")
	}
	source.fail = "/workspace/result.txt"
	file, entry, e := m.Open("owner", "workspace", "task", manifest.Files[0].ID)
	if e != nil {
		t.Fatal(e)
	}
	data, e := io.ReadAll(file)
	file.Close()
	if e != nil || string(data) != "result" || entry.Size != 6 {
		t.Fatal("archived content changed")
	}
	if source.reads != 1 {
		t.Fatal("archive download accessed sandbox")
	}
	if _, _, e = m.Open("other-owner", "workspace", "task", manifest.Files[0].ID); e == nil {
		t.Fatal("cross-owner archive exposed")
	}
}
func TestPartialCaptureNeverPublishesSuccess(t *testing.T) {
	m := Manager{Root: t.TempDir()}
	source := fixture()
	source.files = append(source.files, cubesandbox.File{Path: "/workspace/second.txt", Size: 1})
	source.fail = "/workspace/second.txt"
	_, e := m.Capture(context.Background(), cubesandbox.Scope{OwnerID: "owner", WorkspaceID: "workspace"}, "task", "sandbox", source)
	if e == nil {
		t.Fatal("partial archive reported success")
	}
	if _, e = m.Manifest("owner", "workspace", "task"); !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("partial archive was committed: %v", e)
	}
	entries, e := os.ReadDir(filepath.Join(m.Root, "owner", "workspace"))
	if e != nil || len(entries) != 0 {
		t.Fatal("task-owned temporary archive not removed")
	}
}
func TestArchiveRejectsUnsafePathsAndOversizedFile(t *testing.T) {
	for _, file := range []cubesandbox.File{{Path: "/workspace/../../outside", Size: 1}, {Path: "/workspace/huge", Size: MaxFileBytes + 1}} {
		m := Manager{Root: t.TempDir()}
		source := fixture()
		source.files = []cubesandbox.File{file}
		if _, e := m.Capture(context.Background(), cubesandbox.Scope{OwnerID: "owner", WorkspaceID: "workspace"}, "task", "sandbox", source); e == nil {
			t.Fatal("unsafe archive accepted")
		}
		if source.reads != 0 {
			t.Fatal("unsafe file read before validating limits")
		}
	}
	m := Manager{Root: t.TempDir()}
	if _, e := m.Capture(context.Background(), cubesandbox.Scope{OwnerID: "../escape", WorkspaceID: "workspace"}, "task", "sandbox", fixture()); e == nil {
		t.Fatal("unsafe owner ID accepted")
	}
}
func TestArchiveDetectsModifiedArtifact(t *testing.T) {
	m := Manager{Root: t.TempDir()}
	manifest, e := m.Capture(context.Background(), cubesandbox.Scope{OwnerID: "owner", WorkspaceID: "workspace"}, "task", "sandbox", fixture())
	if e != nil {
		t.Fatal(e)
	}
	id := manifest.Files[0].ID
	if e = os.WriteFile(filepath.Join(m.Root, "owner", "workspace", "task", id), []byte("broken"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, _, e = m.Open("owner", "workspace", "task", id); e == nil {
		t.Fatal("modified artifact passed SHA256 receipt check")
	}
}

func TestArchiveDoesNotRearchivePersistentInputs(t *testing.T) {
	source := fixture()
	// If Capture traverses uploads this source returns an invalid child path;
	// even a directory containing 32 MiB inputs must not consume output budget.
	source.files = append(source.files, cubesandbox.File{Path: "/workspace/uploads", Name: "uploads", IsDir: true, Size: 32 << 20})
	m := Manager{Root: t.TempDir()}
	manifest, err := m.Capture(context.Background(), cubesandbox.Scope{OwnerID: "owner", WorkspaceID: "workspace"}, "task", "sandbox", source)
	if err != nil || len(manifest.Files) != 1 || source.reads != 1 {
		t.Fatal("inputs prevented output archive", err)
	}
}
