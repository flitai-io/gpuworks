package appsnapshot

import (
	"os"
	"path/filepath"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/appindex"
)

// The embedded index verifies (every compose file against its digest, the
// app format and what the index says of it) and is exactly what apps.lock
// pins: regenerate both with make apps-snapshot, never edit them by hand.
func TestTheEmbeddedIndexIsWhatTheLockPins(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "apps.lock"))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := appindex.ParseLock(raw)
	if err != nil {
		t.Fatal(err)
	}
	x, err := appindex.CheckSnapshot(FS(), lock, accelerator.KnownVendors())
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Apps) == 0 {
		t.Fatal("the server embeds no app")
	}
	for _, a := range x.Apps {
		if len(a.Versions) != 1 {
			t.Fatalf("%s: the snapshot holds %d versions, want the one pinned", a.Name, len(a.Versions))
		}
	}
}
