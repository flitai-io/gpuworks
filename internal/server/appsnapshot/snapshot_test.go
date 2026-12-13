package appsnapshot

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/appindex"
	"gpuworks.ai/gpuworks/internal/appspec"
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

// Every image the embedded apps run carries its own copies in the mirrors
// the first-party images are published to, and no other image's: the index
// picks, per image, the sources with its repository and tag.
func TestEveryEmbeddedImageCarriesItsMirrorCopies(t *testing.T) {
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
	for _, a := range x.Apps {
		for _, img := range a.Versions[0].Images {
			want := []string{"swr.cn-southwest-2.myhuaweicloud.com/" + img.Ref, "quay.io/" + img.Ref}
			if !slices.Equal(img.Sources, want) {
				t.Errorf("%s %s: %s sources %v, want %v", a.Name, a.Versions[0].Version, img.Ref, img.Sources, want)
			}
			for _, s := range img.Sources {
				if !appspec.ImageSourceNames(s, img.Ref) {
					t.Errorf("%s: source %s does not name %s", a.Name, s, img.Ref)
				}
			}
		}
	}
}
