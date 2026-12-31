package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// auxiliarySQLiteNames are optional companion SQLite databases in a server
// data directory that SnapshotSQLiteDataDir snapshots alongside gpuworks.db
// when present.
var auxiliarySQLiteNames = []string{"stats.db", "ux.db", "logs.db", "metrics.db"}

// SnapshotSQLiteOptions configures SnapshotSQLiteDataDirWith.
type SnapshotSQLiteOptions struct {
	// SkipAuxiliary skips companion SQLite databases (stats.db, ux.db,
	// logs.db, metrics.db), avoiding long read snapshots on large logs/metrics
	// databases that can delay WAL checkpoints on busy hosts.
	SkipAuxiliary bool
	// IncludeAssets exports optional non-SQLite control-plane state
	// (ssh-hostkeys.json, model-logos/, benchmark-artifacts/, batch-files/)
	// into <outDir>/assets/ with a SHA-256 assets-manifest.json.
	IncludeAssets bool
}

// SQLiteDataSnapshot describes a consistent live snapshot taken from a running
// SQLite server data directory without stopping the server.
type SQLiteDataSnapshot struct {
	OutDir          string                `json:"out_dir"`
	DatabaseBytes   int64                 `json:"database_bytes"`
	DatabaseSHA256  string                `json:"database_sha256"`
	MasterKeySHA256 string                `json:"master_key_sha256"`
	Auxiliary       []string              `json:"auxiliary,omitempty"`
	Assets          []SQLiteSnapshotAsset `json:"assets,omitempty"`
	Elapsed         time.Duration         `json:"-"`
	ElapsedMs       int64                 `json:"elapsed_ms"`
}

// SnapshotSQLiteDataDir takes a consistent, self-contained hot snapshot of a
// SQLite data directory (gpuworks.db, master.key, and optional auxiliary
// SQLite databases) into outDir without stopping the running server.
func SnapshotSQLiteDataDir(ctx context.Context, dataDir, outDir string) (SQLiteDataSnapshot, error) {
	return SnapshotSQLiteDataDirWith(ctx, dataDir, outDir, SnapshotSQLiteOptions{})
}

// SnapshotSQLiteDataDirWith is SnapshotSQLiteDataDir with explicit options.
//
// Each SQLite database is opened read-only and copied via VACUUM main INTO,
// which acquires only a shared read snapshot over committed WAL frames and
// produces a single standalone file needing no -wal or -shm sidecars, then
// verified with PRAGMA integrity_check. All files are staged inside a private
// sibling temp directory, fsynced, and published atomically via os.Rename so
// an interruption never leaves a partial snapshot at outDir.
func SnapshotSQLiteDataDirWith(ctx context.Context, dataDir, outDir string, opts SnapshotSQLiteOptions) (SQLiteDataSnapshot, error) {
	start := elapsedClock()
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(outDir) == "" {
		return SQLiteDataSnapshot{}, errors.New("data directory and output directory are required")
	}
	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return SQLiteDataSnapshot{}, err
	}
	absOut, err := filepath.Abs(outDir)
	if err != nil {
		return SQLiteDataSnapshot{}, err
	}
	if err := checkSnapshotOutputOutsideData(absData, absOut); err != nil {
		return SQLiteDataSnapshot{}, err
	}
	if _, err := os.Lstat(absOut); err == nil {
		return SQLiteDataSnapshot{}, fmt.Errorf("snapshot output directory %s already exists", absOut)
	} else if !errors.Is(err, os.ErrNotExist) {
		return SQLiteDataSnapshot{}, fmt.Errorf("inspect snapshot output directory %s: %w", absOut, err)
	}
	if _, err := os.Lstat(filepath.Join(absData, "gpuworks.db.dqlite")); err == nil {
		return SQLiteDataSnapshot{}, errors.New("data directory holds a replicated database (gpuworks.db.dqlite), not a SQLite database")
	} else if !errors.Is(err, os.ErrNotExist) {
		return SQLiteDataSnapshot{}, err
	}
	srcDB := filepath.Join(absData, "gpuworks.db")
	if err := requireRegularSourceFile(srcDB); err != nil {
		return SQLiteDataSnapshot{}, err
	}
	srcKey := filepath.Join(absData, "master.key")
	if err := requireRegularSourceFile(srcKey); err != nil {
		return SQLiteDataSnapshot{}, err
	}

	parent := filepath.Dir(absOut)
	stageDir, err := os.MkdirTemp(parent, "."+filepath.Base(absOut)+".part-*")
	if err != nil {
		return SQLiteDataSnapshot{}, fmt.Errorf("create staging directory in %s: %w", parent, err)
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stageDir)
		}
	}()
	if err := os.Chmod(stageDir, 0o700); err != nil {
		return SQLiteDataSnapshot{}, fmt.Errorf("chmod staging directory %s: %w", stageDir, err)
	}

	dstDB := filepath.Join(stageDir, "gpuworks.db")
	if err := snapshotOneSQLiteFile(ctx, srcDB, dstDB); err != nil {
		return SQLiteDataSnapshot{}, fmt.Errorf("snapshot gpuworks.db: %w", err)
	}
	dbBytes, dbSum, err := hashSnapshotFile(dstDB)
	if err != nil {
		return SQLiteDataSnapshot{}, err
	}

	dstKey := filepath.Join(stageDir, "master.key")
	if err := copyPrivateSnapshotFile(srcKey, dstKey); err != nil {
		return SQLiteDataSnapshot{}, fmt.Errorf("copy master.key: %w", err)
	}
	_, keySum, err := hashSnapshotFile(dstKey)
	if err != nil {
		return SQLiteDataSnapshot{}, err
	}

	var aux []string
	if !opts.SkipAuxiliary {
		for _, name := range auxiliarySQLiteNames {
			src := filepath.Join(absData, name)
			info, err := os.Lstat(src)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return SQLiteDataSnapshot{}, err
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if err := snapshotOneSQLiteFile(ctx, src, filepath.Join(stageDir, name)); err != nil {
				return SQLiteDataSnapshot{}, fmt.Errorf("snapshot %s: %w", name, err)
			}
			aux = append(aux, name)
		}
	}

	var assets []SQLiteSnapshotAsset
	if opts.IncludeAssets {
		assets, err = snapshotSQLiteAssets(ctx, absData, stageDir)
		if err != nil {
			return SQLiteDataSnapshot{}, err
		}
	}

	if err := syncSnapshotDir(stageDir); err != nil {
		return SQLiteDataSnapshot{}, err
	}
	if _, err := os.Lstat(absOut); err == nil {
		return SQLiteDataSnapshot{}, fmt.Errorf("snapshot output directory %s already exists", absOut)
	} else if !errors.Is(err, os.ErrNotExist) {
		return SQLiteDataSnapshot{}, fmt.Errorf("inspect snapshot output directory %s: %w", absOut, err)
	}
	if err := os.Rename(stageDir, absOut); err != nil {
		return SQLiteDataSnapshot{}, fmt.Errorf("publish snapshot %s: %w", absOut, err)
	}
	published = true
	if err := syncSnapshotDir(parent); err != nil {
		return SQLiteDataSnapshot{}, err
	}

	elapsed := time.Since(start)
	return SQLiteDataSnapshot{
		OutDir:          absOut,
		DatabaseBytes:   dbBytes,
		DatabaseSHA256:  dbSum,
		MasterKeySHA256: keySum,
		Auxiliary:       aux,
		Assets:          assets,
		Elapsed:         elapsed,
		ElapsedMs:       elapsed.Milliseconds(),
	}, nil
}

func checkSnapshotOutputOutsideData(absData, absOut string) error {
	if snapshotPathWithin(absData, absOut) {
		return fmt.Errorf("output directory %s must be outside data directory %s", absOut, absData)
	}
	realData, dataErr := filepath.EvalSymlinks(absData)
	realParent, parentErr := filepath.EvalSymlinks(filepath.Dir(absOut))
	if dataErr == nil && parentErr == nil {
		realOut := filepath.Join(realParent, filepath.Base(absOut))
		if snapshotPathWithin(realData, realOut) {
			return fmt.Errorf("output directory %s resolves inside data directory %s", absOut, realData)
		}
	}
	return nil
}

func snapshotPathWithin(dir, target string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func requireRegularSourceFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s must be a regular file", path)
	}
	return nil
}

func snapshotOneSQLiteFile(ctx context.Context, src, dst string) error {
	db, err := openSQLiteImportReader(ctx, src, false)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := vacuumSQLiteInto(ctx, db, dst); err != nil {
		return err
	}
	return checkSQLiteIntegrity(ctx, dst)
}

func vacuumSQLiteInto(ctx context.Context, source *sql.DB, path string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("create snapshot file %s: %w", path, err)
	}
	defer file.Close()
	if _, err := source.ExecContext(ctx, "VACUUM main INTO ?", path); err != nil {
		return fmt.Errorf("VACUUM INTO %s: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync snapshot file %s: %w", path, err)
	}
	return nil
}

func checkSQLiteIntegrity(ctx context.Context, path string) error {
	checkDB, err := openSQLiteImportReader(ctx, path, true)
	if err != nil {
		return fmt.Errorf("reopen snapshot for integrity check: %w", err)
	}
	defer checkDB.Close()
	rows, err := checkDB.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return fmt.Errorf("integrity check snapshot: %w", err)
	}
	defer rows.Close()
	var results int
	var problems []string
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			return fmt.Errorf("scan integrity check row: %w", err)
		}
		results++
		if result != "ok" {
			problems = append(problems, result)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("integrity check snapshot: %w", err)
	}
	if len(problems) > 0 {
		return fmt.Errorf("snapshot failed integrity check: %s", strings.Join(problems, "; "))
	}
	if results != 1 {
		return fmt.Errorf("incomplete integrity check: results=%d", results)
	}
	return nil
}

func syncSnapshotDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open directory %s for sync: %w", dir, err)
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync directory %s: %w", dir, err)
	}
	return nil
}

func copyPrivateSnapshotFile(src, dst string) (retErr error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, out.Close()) }()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

func hashSnapshotFile(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}
