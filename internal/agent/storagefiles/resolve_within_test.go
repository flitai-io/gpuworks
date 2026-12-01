package storagefiles

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestResolveWithinKeepsThePathInsideTheStorage(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "apps", "existing"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveWithin(root, "apps/existing/new/deeper")
	if err != nil || got != filepath.Join(root, "apps", "existing", "new", "deeper") {
		t.Fatalf("missing path below root = %q, %v", got, err)
	}

	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "apps", "escape")); err != nil {
		t.Fatal(err)
	}
	var refused *proto.StorageFilesError
	if _, err := ResolveWithin(root, "apps/escape/data"); !errors.As(err, &refused) || refused.Code != proto.StorageFilesErrPathInvalid {
		t.Fatalf("a link out of the storage = %v", err)
	}
	if _, err := ResolveWithin(root, "../elsewhere"); !errors.As(err, &refused) || refused.Code != proto.StorageFilesErrPathInvalid {
		t.Fatalf("a parent reference = %v", err)
	}
}
