package storagefiles

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
)

// UnpackModelTar reads a local file through the storage root. Reuse the
// upload extractor's staging, space/entry limits and no-overwrite commit.
func (s *Service) UnpackModelTar(ctx context.Context, id uint, source, staging string) (string, error) {
	return s.unpackModelTar(ctx, id, source, staging, nil)
}

func (s *Service) unpackModelTar(ctx context.Context, id uint, source, staging string, job *unpackJob) (string, error) {
	root, err := s.root(id, true)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, source)
	if err != nil || !filepath.IsLocal(rel) || !strings.EqualFold(filepath.Ext(rel), ".tar") {
		return "", refuse(proto.StorageFilesErrPathInvalid, "select the local storage containing the .tar file")
	}
	clean, err := proto.CleanStorageRel(filepath.ToSlash(rel))
	if err != nil || strings.HasPrefix(clean, proto.StorageMetaDir+"/") {
		return "", refuse(proto.StorageFilesErrPathInvalid, "select a model tar in the user area of the local storage")
	}
	resolved, err := resolve(root, clean, true)
	if err != nil {
		return "", err
	}
	if resolved.real != clean {
		return "", refuse(proto.StorageFilesErrPathInvalid, "select the real archive path inside this storage")
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return "", asFilesError(err)
	}
	defer r.Close()
	info, err := r.Lstat(rel)
	if err != nil {
		return "", asFilesError(err)
	}
	if !info.Mode().IsRegular() {
		return "", refuse(proto.StorageFilesErrPathInvalid, "%s is not a regular archive", source)
	}
	f, err := r.Open(rel)
	if err != nil {
		return "", asFilesError(err)
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return "", refuse(proto.StorageFilesErrPathInvalid, "archive changed before opening: %s", source)
	}
	name := strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel))
	if name == "" || name == "." || name == ".." {
		return "", refuse(proto.StorageFilesErrPathInvalid, "invalid archive name")
	}
	dst := filepath.Join(proto.StorageFilesDir, name)
	h := proto.StreamHeader{StorageID: id, Rel: dst, Size: info.Size(), Staging: staging, Extract: proto.StorageArchiveTar}
	var reader io.Reader = f
	if job != nil {
		job.total.Store(info.Size())
		reader = io.TeeReader(f, job)
	}
	if _, err := s.receiveAtRoot(ctx, h, &body{r: reader, limit: info.Size()}, root); err != nil {
		var fe *proto.StorageFilesError
		if errors.As(err, &fe) && fe.Code == proto.StorageFilesErrExists {
			existing, openErr := unpackedModelDir(r, dst)
			if openErr != nil {
				return "", err
			}
			return "", &proto.RPCError{Code: proto.ErrorModelArchiveDestinationExists, Message: "the unpack destination already exists", Params: map[string]any{"path": filepath.Join(root, existing)}}
		}
		return "", asFilesError(err)
	}
	dir, err := unpackedModelDir(r, dst)
	if err != nil {
		return "", asFilesError(err)
	}
	return filepath.Join(root, dir), nil
}

// A delivery may have one enclosing directory. A conflict can be a file or
// symlink left by an unrelated operation; never offer it as a model directory.
func unpackedModelDir(root *os.Root, dst string) (string, error) {
	info, err := root.Lstat(dst)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", refuse(proto.StorageFilesErrPathInvalid, "the unpack destination is not a directory")
	}
	dir, err := root.Open(dst)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(2)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if len(entries) == 1 && entries[0].IsDir() {
		return filepath.Join(dst, entries[0].Name()), nil
	}
	return dst, nil
}
