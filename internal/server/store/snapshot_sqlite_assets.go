package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// snapshotAssetEntries lists optional non-SQLite control-plane data directory
// files and subdirectories exported when SnapshotSQLiteOptions.IncludeAssets is
// set. Large local caches (images/, catalog-packages/) are intentionally excluded.
var snapshotAssetEntries = []string{
	"ssh-hostkeys.json",
	"model-logos",
	"benchmark-artifacts",
	"batch-files",
}

// SQLiteSnapshotAsset describes one non-SQLite control-plane file captured
// under <outDir>/assets/ alongside a live SQLite snapshot.
type SQLiteSnapshotAsset struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Mode   uint32 `json:"mode"`
}

// SQLiteSnapshotAssetManifest is written to <outDir>/assets-manifest.json when
// SnapshotSQLiteOptions.IncludeAssets captures one or more asset files.
type SQLiteSnapshotAssetManifest struct {
	Version int                   `json:"version"`
	Assets  []SQLiteSnapshotAsset `json:"assets"`
}

func snapshotSQLiteAssets(ctx context.Context, absData, stageDir string) ([]SQLiteSnapshotAsset, error) {
	root, err := os.OpenRoot(absData)
	if err != nil {
		return nil, fmt.Errorf("open data directory root: %w", err)
	}
	defer root.Close()

	assetsRoot := filepath.Join(stageDir, "assets")
	createdDirs := map[string]bool{}
	var assets []SQLiteSnapshotAsset
	for _, entry := range snapshotAssetEntries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, err := root.Lstat(entry)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("inspect asset %s: %w", entry, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("asset %s must not be a symlink", entry)
		}
		if info.Mode().IsRegular() {
			asset, err := copyRootSnapshotAssetFile(root, entry, assetsRoot, info.Mode().Perm(), createdDirs)
			if err != nil {
				return nil, err
			}
			assets = append(assets, asset)
			continue
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("asset %s must be a regular file or directory", entry)
		}
		dirAssets, err := copyRootSnapshotAssetTree(ctx, root, entry, assetsRoot, createdDirs)
		if err != nil {
			return nil, err
		}
		assets = append(assets, dirAssets...)
	}
	if len(assets) == 0 {
		return nil, nil
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].Path < assets[j].Path })
	manifestBytes, err := json.MarshalIndent(SQLiteSnapshotAssetManifest{
		Version: 1,
		Assets:  assets,
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	manifestBytes = append(manifestBytes, '\n')
	manifestPath := filepath.Join(stageDir, "assets-manifest.json")
	f, err := os.OpenFile(manifestPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(manifestBytes); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	// Sync every created asset subdirectory deepest-first, then assetsRoot.
	dirs := make([]string, 0, len(createdDirs))
	for d := range createdDirs {
		dirs = append(dirs, d)
	}
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, d := range dirs {
		if err := syncSnapshotDir(d); err != nil {
			return nil, err
		}
	}
	return assets, syncSnapshotDir(assetsRoot)
}

func copyRootSnapshotAssetTree(ctx context.Context, root *os.Root, relRoot, assetsRoot string, createdDirs map[string]bool) ([]SQLiteSnapshotAsset, error) {
	var out []SQLiteSnapshotAsset
	var walk func(relDir string) error
	walk = func(relDir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		dirFile, err := root.Open(relDir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		entries, readErr := dirFile.ReadDir(-1)
		_ = dirFile.Close()
		if readErr != nil {
			return readErr
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := entry.Name()
			childRel := relDir + "/" + name
			info, err := root.Lstat(childRel)
			if errors.Is(err, os.ErrNotExist) {
				// Transient temp file vanished during a live snapshot.
				if strings.HasPrefix(name, ".") {
					continue
				}
				return err
			}
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("asset entry %s must not be a symlink", childRel)
			}
			if info.IsDir() {
				if err := walk(childRel); err != nil {
					return err
				}
				continue
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("asset entry %s must be a regular file", childRel)
			}
			asset, err := copyRootSnapshotAssetFile(root, childRel, assetsRoot, info.Mode().Perm(), createdDirs)
			if errors.Is(err, os.ErrNotExist) && strings.HasPrefix(name, ".") {
				continue
			}
			if err != nil {
				return err
			}
			out = append(out, asset)
		}
		return nil
	}
	return out, walk(relRoot)
}

func copyRootSnapshotAssetFile(root *os.Root, relSlash, assetsRoot string, perm fs.FileMode, createdDirs map[string]bool) (SQLiteSnapshotAsset, error) {
	in, err := root.Open(relSlash)
	if err != nil {
		return SQLiteSnapshotAsset{}, fmt.Errorf("open asset %s: %w", relSlash, err)
	}
	defer in.Close()
	stat, err := in.Stat()
	if err != nil {
		return SQLiteSnapshotAsset{}, fmt.Errorf("stat asset %s: %w", relSlash, err)
	}
	if !stat.Mode().IsRegular() {
		return SQLiteSnapshotAsset{}, fmt.Errorf("asset %s is not a regular file", relSlash)
	}
	dst := filepath.Join(assetsRoot, filepath.FromSlash(relSlash))
	parent := filepath.Dir(dst)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return SQLiteSnapshotAsset{}, err
	}
	for cur := parent; strings.HasPrefix(cur, assetsRoot+string(filepath.Separator)); cur = filepath.Dir(cur) {
		createdDirs[cur] = true
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return SQLiteSnapshotAsset{}, fmt.Errorf("create asset %s: %w", relSlash, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return SQLiteSnapshotAsset{}, fmt.Errorf("copy asset %s: %w", relSlash, err)
	}
	if err := errors.Join(out.Sync(), out.Close()); err != nil {
		_ = os.Remove(dst)
		return SQLiteSnapshotAsset{}, fmt.Errorf("sync asset %s: %w", relSlash, err)
	}
	size, sum, err := hashSnapshotFile(dst)
	if err != nil {
		return SQLiteSnapshotAsset{}, err
	}
	// Always keep owner read/write bits while stripping group/other write bits.
	safeMode := uint32(perm&0o644) | 0o600
	return SQLiteSnapshotAsset{
		Path:   relSlash,
		Size:   size,
		SHA256: sum,
		Mode:   safeMode,
	}, nil
}
