package planning

import (
	"encoding/hex"
	"strings"

	"gpuworks.ai/gpuworks/internal/accelerator"
	enginenames "gpuworks.ai/gpuworks/internal/engines"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// ImageRefReader is the read a launch needs to find its image's catalog row;
// *store.Store satisfies it. A reference pinned by digest also reaches the
// official row that declares that digest, since a template may name the same
// image through its private registry.
type ImageRefReader interface {
	ResolveImageRef(ref string) (*store.Image, error)
	ImageByRegistryDigest(digest string) (*store.Image, error)
}

// ImageKVOffloadOf is what the catalog row of a launch's image declares about
// the engine's native KV offload (ADR 0098). An image the catalog does not
// have, or a row that declares nothing, yields the zero value, which leaves
// the launch as it was.
func ImageKVOffloadOf(images ImageRefReader, ref string) deploy.ImageKVOffload {
	return lookupCatalogImage(images, ref).kvOffload()
}

// catalogImageLookup is one read of a launch's image from the catalog. A
// launch plan needs several facts of the row (its size, its node cache
// record, its KV offload declaration) and reads it once for all of them.
type catalogImageLookup struct {
	ref   string
	image *store.Image
}

func lookupCatalogImage(images ImageRefReader, ref string) *catalogImageLookup {
	lookup := &catalogImageLookup{ref: strings.TrimSpace(ref)}
	if images == nil || lookup.ref == "" {
		return lookup
	}
	// A digest pin names content, not a registry spelling: the official
	// catalog row that declares the digest owns the capability declaration
	// even when a custom alias carrying the same pin would resolve first.
	// Acquisition and node-cache identity still resolve the requested
	// reference through ResolveImageRef on their own.
	if digest, ok := pinnedDigest(lookup.ref); ok {
		if row, err := images.ImageByRegistryDigest(digest); err == nil {
			lookup.image = row
			return lookup
		}
	}
	if row, err := images.ResolveImageRef(lookup.ref); err == nil {
		lookup.image = row
	}
	return lookup
}

// pinnedDigest is the digest of a reference the user, a deployment or a
// template pinned with @sha256:<64 hex>.
func pinnedDigest(ref string) (string, bool) {
	_, digest, ok := strings.Cut(strings.TrimSpace(ref), "@")
	if !ok || len(digest) != len("sha256:")+64 || !strings.HasPrefix(digest, "sha256:") {
		return "", false
	}
	if _, err := hex.DecodeString(digest[len("sha256:"):]); err != nil {
		return "", false
	}
	return digest, true
}

// row is the catalog row the lookup read, nil when it read none: the catalog
// has no such image, or the plan had no store to read it from.
func (l *catalogImageLookup) row() *store.Image {
	if l == nil {
		return nil
	}
	return l.image
}

func (l *catalogImageLookup) sizeBytes() int64 {
	if row := l.row(); row != nil && row.SizeBytes > 0 {
		return row.SizeBytes
	}
	return 0
}

func (l *catalogImageLookup) kvOffload() deploy.ImageKVOffload {
	if l == nil || l.image == nil {
		return deploy.ImageKVOffload{}
	}
	return deploy.ImageKVOffload{
		Image:         l.ref,
		MemoryTier:    enginenames.KVTierSupport(l.image.KVMemoryTier),
		DiskTier:      enginenames.KVTierSupport(l.image.KVDiskTier),
		NeedsHMAOff:   l.image.KVNeedsHMAOff,
		DiskMinKernel: l.image.KVDiskMinKernel,
	}
}

// ImageCapabilitiesOf reads the deployment policy for an explicitly selected image.
func ImageCapabilitiesOf(images ImageRefReader, ref string) deploy.ImageCapabilities {
	return lookupCatalogImage(images, ref).capabilities()
}

func (l *catalogImageLookup) capabilities() deploy.ImageCapabilities {
	if l.row() == nil {
		return deploy.ImageCapabilities{}
	}
	return deploy.ImageCapabilities{
		KVOffload:     l.kvOffload(),
		DGPUSupported: l.image.DGPUSupported,
		Vendor:        accelerator.VendorBrand(accelerator.FrameworkVendor(l.image.Framework)),
	}
}
