package storagefiles

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
)

// UnpackModelTar reads a local file through the storage root. Reuse the
// upload extractor's staging, space/entry limits and no-overwrite commit.
func (s *Service) UnpackModelTar(ctx context.Context, id uint, source, staging string) (string, error) {
	root, err := s.root(id, true)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, source)
	if err != nil || !filepath.IsLocal(rel) || !strings.EqualFold(filepath.Ext(rel), ".tar") {
		return "", fmt.Errorf("select the local storage containing the .tar file")
	}
	clean, err := proto.CleanStorageRel(filepath.ToSlash(rel))
	if err != nil || strings.HasPrefix(clean, proto.StorageMetaDir+"/") {
		return "", fmt.Errorf("select a model tar in the user area of the local storage")
	}
	resolved, err := resolve(root, clean, true)
	if err != nil {
		return "", err
	}
	if resolved.real != clean {
		return "", fmt.Errorf("select the real archive path inside this storage")
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer r.Close()
	info, err := r.Lstat(rel)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular archive", source)
	}
	f, err := r.Open(rel)
	if err != nil {
		return "", err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return "", fmt.Errorf("archive changed before opening: %s", source)
	}
	name := strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel))
	if name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("invalid archive name")
	}
	dst := filepath.Join(proto.StorageFilesDir, name)
	h := proto.StreamHeader{StorageID: id, Rel: dst, Size: info.Size(), Staging: staging, Extract: proto.StorageArchiveTar}
	if _, err := s.receiveAtRoot(ctx, h, &body{r: f, limit: info.Size()}, root); err != nil {
		return "", err
	}
	path := filepath.Join(root, dst)
	// Model deliveries can contain a single enclosing directory.
	if dir, err := os.Open(path); err == nil {
		defer dir.Close()
		entries, _ := dir.ReadDir(2)
		if len(entries) == 1 && entries[0].IsDir() {
			path = filepath.Join(path, entries[0].Name())
		}
	}
	return path, nil
}
