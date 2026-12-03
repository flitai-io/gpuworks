package imagecatalog

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"gpuworks.ai/gpuworks/internal/server/imagecatalog/manifest"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog/pullref"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// ActiveManifest retains the exact system manifest imported by this site.
// The existing catalog version and source select the file; capability facts
// never go through image rows or the node's image-delivery resolver.
type ActiveManifest struct {
	dir   string
	store *store.Store
	seed  manifest.Manifest

	mu      sync.Mutex
	cached  os.FileInfo
	current manifest.Manifest
}

func OpenActiveManifest(dir string, st *store.Store) (*ActiveManifest, error) {
	seed, err := Seed()
	if err != nil {
		return nil, err
	}
	return &ActiveManifest{dir: dir, store: st, seed: seed}, nil
}

// Labels in an uploaded catalog are operator input. Hash the identity for a
// safe filename; the server build qualifies it because an upgrade reapplies
// its bundled catalog. Uploads and distribution-channel imports are distinct.
func (a *ActiveManifest) path(state store.OfficialCatalogState) string {
	key := fmt.Sprintf("%q/%t/%q", state.SeededBuild, state.ImageCatalogUploaded, state.ImageCatalogVersion)
	return filepath.Join(a.dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(key))))
}

// Import stages the complete file before applying the catalog. An invalid
// upload or a rejected catalog never replaces the file used by evaluations.
func (a *ActiveManifest) Import(st *store.Store, body []byte, uploaded bool) (manifest.Result, error) {
	if a == nil {
		result, err := ImportManifest(st, body)
		if err == nil {
			err = st.RecordImageCatalogImport(result.CatalogVersion, uploaded)
		}
		return result, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	state, err := st.OfficialCatalogState()
	if err != nil {
		return manifest.Result{}, err
	}
	m, err := manifest.Parse(body)
	if err != nil {
		return manifest.Result{}, fmt.Errorf("%w: %v", ErrManifestInvalid, err)
	}
	if m.IsLegacyProjection() {
		return manifest.Result{}, ErrLegacyProjection
	}
	old := a.path(state)
	state.ImageCatalogVersion, state.ImageCatalogUploaded = strings.TrimSpace(m.CatalogVersion), uploaded
	path := a.path(state)
	staged, err := a.stage(body)
	if err != nil {
		return manifest.Result{}, err
	}
	defer os.Remove(staged)
	directory, err := os.Open(a.dir)
	if err != nil {
		return manifest.Result{}, err
	}
	defer directory.Close()

	// A new version can be installed durably while the database still points
	// at the previous file. A refusal leaves that active file untouched.
	publish := func() error {
		if err := os.Rename(staged, path); err != nil {
			return err
		}
		return directory.Sync()
	}
	if path != old {
		if err := publish(); err != nil {
			return manifest.Result{}, err
		}
	}
	// Reusing an active version is allowed. Keep the previous inode so a
	// failed directory sync can restore the last successful declaration.
	previous := staged + ".previous"
	if path == old {
		if err := os.Link(old, previous); err != nil && !errors.Is(err, os.ErrNotExist) {
			return manifest.Result{}, err
		}
		defer os.Remove(previous)
	}
	result, err := manifest.ImportOfficial(m, manifestSink{store: st}, manifest.ImportOptions{})
	if err == nil && path != old {
		err = st.RecordImageCatalogImport(result.CatalogVersion, uploaded)
	}
	if err != nil {
		if path != old {
			_ = os.Remove(path)
		}
		return result, err
	}
	if path == old {
		if err := publish(); err != nil {
			if restore := os.Rename(previous, old); errors.Is(restore, os.ErrNotExist) {
				_ = os.Remove(path)
			}
			return result, err
		}
	} else {
		_ = os.Remove(old)
	}
	a.cached = nil
	return result, nil
}

func (a *ActiveManifest) stage(body []byte) (string, error) {
	if err := os.MkdirAll(a.dir, 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(a.dir, ".import-*")
	if err != nil {
		return "", err
	}
	_, err = f.Write(body)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// Version only consults a file matching the active catalog. A site upgraded
// from a build that did not keep an uploaded file has no evidence for it.
func (a *ActiveManifest) Version(ref string) *manifest.ManifestVersion {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	state, err := a.store.OfficialCatalogState()
	if err != nil {
		return nil
	}
	path := a.path(state)
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) && !state.ImageCatalogUploaded && state.ImageCatalogVersion == a.seed.CatalogVersion {
		return findManifestVersion(a.seed, ref)
	}
	if err != nil {
		return nil
	}
	if a.cached == nil || !os.SameFile(a.cached, info) || a.cached.ModTime() != info.ModTime() {
		body, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		m, err := manifest.Parse(body)
		if err != nil || strings.TrimSpace(m.CatalogVersion) != state.ImageCatalogVersion {
			return nil
		}
		a.current, a.cached = m, info
	}
	return findManifestVersion(a.current, ref)
}

// Prefer canonical references before mirrors, just as the catalog does. A
// pin identifies the declared digest at one of the version's repositories.
func findManifestVersion(m manifest.Manifest, ref string) *manifest.ManifestVersion {
	key := pullref.RefKey(ref)
	if key == "" {
		return nil
	}
	var alias *manifest.ManifestVersion
	for _, s := range m.Series {
		for i := range s.Versions {
			v := &s.Versions[i]
			if pullref.SameRef(v.ImageRef, ref) {
				return v
			}
			if alias != nil {
				continue
			}
			if matchesManifestRef(key, v.ImageRef, v.RegistryDigest) {
				alias = v
				continue
			}
			for _, source := range v.RegistrySources {
				if !pullref.IsArchiveURL(source) && matchesManifestRef(key, source, v.RegistryDigest) {
					alias = v
					break
				}
			}
		}
	}
	return alias
}

func matchesManifestRef(key, ref, digest string) bool {
	source := pullref.RefKey(ref)
	if key == source {
		return true
	}
	repo, pin, pinned := strings.Cut(key, "@")
	if !pinned || digest == "" || pin != digest {
		return false
	}
	if colon := strings.LastIndex(repo, ":"); colon > strings.LastIndex(repo, "/") {
		repo = repo[:colon]
	}
	return strings.HasPrefix(source, repo+":")
}
