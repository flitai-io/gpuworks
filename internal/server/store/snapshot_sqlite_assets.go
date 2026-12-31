package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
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
	assetsRoot := filepath.Join(stageDir, "assets")
	var assets []SQLiteSnapshotAsset
	for _, entry := range snapshotAssetEntries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		src := filepath.Join(absData, entry)
		info, err := os.Lstat(src)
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
			asset, err := copySnapshotAssetFile(src, assetsRoot, entry, info.Mode().Perm())
			if err != nil {
				return nil, err
			}
			assets = append(assets, asset)
			continue
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("asset %s must be a regular file or directory", entry)
		}
		dirAssets, err := copySnapshotAssetTree(ctx, src, assetsRoot, entry)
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
	return assets, syncSnapshotDir(assetsRoot)
}

func copySnapshotAssetTree(ctx context.Context, srcDir, assetsRoot, relRoot string) ([]SQLiteSnapshotAsset, error) {
	var out []SQLiteSnapshotAsset
	err := filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("asset entry %s must not be a symlink", path)
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(filepath.Join(relRoot, rel))
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("asset entry %s must be a regular file", relSlash)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		asset, err := copySnapshotAssetFile(path, assetsRoot, relSlash, info.Mode().Perm())
		if err != nil {
			return err
		}
		out = append(out, asset)
		return nil
	})
	return out, err
}

func copySnapshotAssetFile(src, assetsRoot, relSlash string, perm fs.FileMode) (SQLiteSnapshotAsset, error) {
	dst := filepath.Join(assetsRoot, filepath.FromSlash(relSlash))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return SQLiteSnapshotAsset{}, err
	}
	if err := copyPrivateSnapshotFile(src, dst); err != nil {
		return SQLiteSnapshotAsset{}, fmt.Errorf("copy asset %s: %w", relSlash, err)
	}
	size, sum, err := hashSnapshotFile(dst)
	if err != nil {
		return SQLiteSnapshotAsset{}, err
	}
	// Preserve read/write owner bits while stripping group/other write bits.
	safeMode := uint32(perm & 0o644)
	if safeMode == 0 {
		safeMode = 0o600
	}
	return SQLiteSnapshotAsset{
		Path:   relSlash,
		Size:   size,
		SHA256: sum,
		Mode:   safeMode,
	}, nil
}
