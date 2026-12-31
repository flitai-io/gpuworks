package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
)

func seedLiveSQLiteDataDir(t *testing.T, dataDir string) (*Store, []byte) {
	t.Helper()
	st, err := OpenWith(filepath.Join(dataDir, "gpuworks.db"), bus.New(), OpenOptions{})
	if err != nil {
		t.Fatalf("open live store: %v", err)
	}
	if err := st.SetSetting("snapshot_canary", `"live-value"`); err != nil {
		st.Close()
		t.Fatalf("set setting: %v", err)
	}
	keyContent := []byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err := os.WriteFile(filepath.Join(dataDir, "master.key"), keyContent, 0o600); err != nil {
		st.Close()
		t.Fatalf("write master.key: %v", err)
	}
	return st, keyContent
}

func seedAuxiliarySQLite(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open aux %s: %v", path, err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE items(id INTEGER PRIMARY KEY, v TEXT); INSERT INTO items(v) VALUES ('ok');`); err != nil {
		t.Fatalf("init aux %s: %v", path, err)
	}
}

func TestSnapshotSQLiteDataDirLiveWhileServing(t *testing.T) {
	dataDir := t.TempDir()
	st, keyContent := seedLiveSQLiteDataDir(t, dataDir)
	defer st.Close()

	// Seed all four auxiliary SQLite databases.
	for _, name := range auxiliarySQLiteNames {
		seedAuxiliarySQLite(t, filepath.Join(dataDir, name))
	}

	// Write concurrently in WAL mode while SnapshotSQLiteDataDir runs (-race).
	stopWrites := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for n := 0; ; n++ {
			select {
			case <-stopWrites:
				return
			default:
				_ = st.SetSetting("concurrent_tick", fmt.Sprintf(`"tick-%d"`, n))
			}
		}
	}()

	outParent := t.TempDir()
	outDir := filepath.Join(outParent, "hot-snap")
	snap, err := SnapshotSQLiteDataDir(context.Background(), dataDir, outDir)
	close(stopWrites)
	wg.Wait()
	if err != nil {
		t.Fatalf("SnapshotSQLiteDataDir: %v", err)
	}
	if snap.DatabaseBytes <= 0 || len(snap.DatabaseSHA256) != 64 || len(snap.MasterKeySHA256) != 64 {
		t.Fatalf("unexpected snapshot metadata: %+v", snap)
	}
	if len(snap.Auxiliary) != len(auxiliarySQLiteNames) {
		t.Fatalf("auxiliary = %v, want %v", snap.Auxiliary, auxiliarySQLiteNames)
	}
	// Verify no staging directories remain beside outDir.
	siblings, err := os.ReadDir(outParent)
	if err != nil {
		t.Fatal(err)
	}
	if len(siblings) != 1 || siblings[0].Name() != "hot-snap" {
		t.Fatalf("unexpected sibling entries after publish: %v", siblings)
	}

	// Open the snapshot independently while the original store is STILL open.
	snapStore, err := OpenWith(filepath.Join(outDir, "gpuworks.db"), bus.New(), OpenOptions{})
	if err != nil {
		t.Fatalf("open snapshot store: %v", err)
	}
	defer snapStore.Close()
	if val := snapStore.GetSetting("snapshot_canary"); val != `"live-value"` {
		t.Fatalf("snapshot setting = %q, want %q", val, `"live-value"`)
	}
	for _, name := range auxiliarySQLiteNames {
		if err := checkSQLiteIntegrity(context.Background(), filepath.Join(outDir, name)); err != nil {
			t.Fatalf("auxiliary %s failed integrity: %v", name, err)
		}
	}

	// Verify master.key mode and contents.
	keyInfo, err := os.Stat(filepath.Join(outDir, "master.key"))
	if err != nil {
		t.Fatalf("stat snapshot master.key: %v", err)
	}
	if keyInfo.Mode().Perm() != 0o600 {
		t.Fatalf("snapshot master.key mode = %o, want 0600", keyInfo.Mode().Perm())
	}
	gotKey, err := os.ReadFile(filepath.Join(outDir, "master.key"))
	if err != nil || string(gotKey) != string(keyContent) {
		t.Fatalf("snapshot master.key mismatch: %q, err=%v", gotKey, err)
	}

	// SkipAuxiliary omits companion SQLite DBs.
	outSkip := filepath.Join(t.TempDir(), "snap-no-aux")
	snapSkip, err := SnapshotSQLiteDataDirWith(context.Background(), dataDir, outSkip, SnapshotSQLiteOptions{SkipAuxiliary: true})
	if err != nil {
		t.Fatalf("SnapshotSQLiteDataDirWith(SkipAuxiliary): %v", err)
	}
	if len(snapSkip.Auxiliary) != 0 {
		t.Fatalf("SkipAuxiliary still snapshotted %v", snapSkip.Auxiliary)
	}
	if _, err := os.Stat(filepath.Join(outSkip, "logs.db")); !os.IsNotExist(err) {
		t.Fatalf("logs.db should not exist when SkipAuxiliary=true")
	}

	// Refuses overwriting an existing output directory.
	if _, err := SnapshotSQLiteDataDir(context.Background(), dataDir, outDir); err == nil {
		t.Fatal("expected error when output directory already exists")
	}
}

func TestSnapshotSQLiteDataDirRefusalsAndEdgeCases(t *testing.T) {
	t.Run("refuses replicated database directory", func(t *testing.T) {
		dataDir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dataDir, "gpuworks.db.dqlite"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := SnapshotSQLiteDataDir(context.Background(), dataDir, filepath.Join(t.TempDir(), "out")); err == nil || !strings.Contains(err.Error(), "gpuworks.db.dqlite") {
			t.Fatalf("got %v, want replicated database refusal", err)
		}
	})

	t.Run("refuses missing or symlink source files", func(t *testing.T) {
		dataDir := t.TempDir()
		if _, err := SnapshotSQLiteDataDir(context.Background(), dataDir, filepath.Join(t.TempDir(), "out")); err == nil {
			t.Fatal("expected error for missing gpuworks.db")
		}
		realKey := filepath.Join(t.TempDir(), "real.key")
		if err := os.WriteFile(realKey, []byte(strings.Repeat("k", 64)), 0o600); err != nil {
			t.Fatal(err)
		}
		st, _ := seedLiveSQLiteDataDir(t, dataDir)
		defer st.Close()
		_ = os.Remove(filepath.Join(dataDir, "master.key"))
		if err := os.Symlink(realKey, filepath.Join(dataDir, "master.key")); err != nil {
			t.Fatal(err)
		}
		if _, err := SnapshotSQLiteDataDir(context.Background(), dataDir, filepath.Join(t.TempDir(), "out")); err == nil || !strings.Contains(err.Error(), "regular file") {
			t.Fatalf("got %v, want regular file refusal for symlink master.key", err)
		}
	})

	t.Run("refuses outDir equal to or inside dataDir including via symlink", func(t *testing.T) {
		realData := t.TempDir()
		st, _ := seedLiveSQLiteDataDir(t, realData)
		defer st.Close()

		if _, err := SnapshotSQLiteDataDir(context.Background(), realData, realData); err == nil {
			t.Fatal("expected error when outDir == dataDir")
		}
		if _, err := SnapshotSQLiteDataDir(context.Background(), realData, filepath.Join(realData, "nested")); err == nil {
			t.Fatal("expected error when outDir is inside dataDir")
		}
		linkParent := t.TempDir()
		dataLink := filepath.Join(linkParent, "data-link")
		if err := os.Symlink(realData, dataLink); err != nil {
			t.Fatal(err)
		}
		if _, err := SnapshotSQLiteDataDir(context.Background(), dataLink, filepath.Join(realData, "via-real")); err == nil || !strings.Contains(err.Error(), "inside data directory") {
			t.Fatalf("got %v, want symlink containment refusal", err)
		}
	})

	t.Run("corrupted db fails integrity and leaves no partial output or staging dir", func(t *testing.T) {
		dataDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dataDir, "gpuworks.db"), []byte("not a valid sqlite file at all"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dataDir, "master.key"), []byte(strings.Repeat("a", 64)), 0o600); err != nil {
			t.Fatal(err)
		}
		outParent := t.TempDir()
		outDir := filepath.Join(outParent, "corrupt-out")
		_, err := SnapshotSQLiteDataDir(context.Background(), dataDir, outDir)
		if err == nil {
			t.Fatal("expected error for corrupted sqlite file")
		}
		if strings.Contains(err.Error(), "incomplete backup retained") {
			t.Fatalf("inaccurate error text for cleaned-up snapshot: %v", err)
		}
		if entries, readErr := os.ReadDir(outParent); readErr != nil || len(entries) != 0 {
			t.Fatalf("leftover entries after failure: %v (err=%v)", entries, readErr)
		}
	})

	t.Run("handles spaces and single quotes in paths", func(t *testing.T) {
		base := t.TempDir()
		dataDir := filepath.Join(base, "my 'data' dir")
		if err := os.Mkdir(dataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		st, _ := seedLiveSQLiteDataDir(t, dataDir)
		defer st.Close()
		outDir := filepath.Join(base, "my 'snap' out")
		snap, err := SnapshotSQLiteDataDir(context.Background(), dataDir, outDir)
		if err != nil {
			t.Fatalf("SnapshotSQLiteDataDir with spaces/quotes: %v", err)
		}
		if snap.OutDir != outDir {
			t.Fatalf("OutDir = %q, want %q", snap.OutDir, outDir)
		}
	})

	t.Run("include-assets exports non-SQLite control-plane state and rejects symlinks", func(t *testing.T) {
		dataDir := t.TempDir()
		st, _ := seedLiveSQLiteDataDir(t, dataDir)
		defer st.Close()
		if err := os.WriteFile(filepath.Join(dataDir, "ssh-hostkeys.json"), []byte(`{"hosts":{}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		logoDir := filepath.Join(dataDir, "model-logos")
		if err := os.MkdirAll(logoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(logoDir, "abc.png"), []byte("pngdata"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Excluded cache directories must not be exported.
		if err := os.MkdirAll(filepath.Join(dataDir, "images"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dataDir, "images", "huge.tar"), []byte("ignored"), 0o600); err != nil {
			t.Fatal(err)
		}

		outDir := filepath.Join(t.TempDir(), "snap-assets")
		snap, err := SnapshotSQLiteDataDirWith(context.Background(), dataDir, outDir, SnapshotSQLiteOptions{
			SkipAuxiliary: true,
			IncludeAssets: true,
		})
		if err != nil {
			t.Fatalf("SnapshotSQLiteDataDirWith IncludeAssets: %v", err)
		}
		if len(snap.Assets) != 2 {
			t.Fatalf("Assets = %+v, want 2 files", snap.Assets)
		}
		rawManifest, err := os.ReadFile(filepath.Join(outDir, "assets-manifest.json"))
		if err != nil {
			t.Fatalf("read assets-manifest.json: %v", err)
		}
		var manifest SQLiteSnapshotAssetManifest
		if err := json.Unmarshal(rawManifest, &manifest); err != nil || manifest.Version != 1 || len(manifest.Assets) != 2 {
			t.Fatalf("unexpected manifest: %s (err=%v)", string(rawManifest), err)
		}
		if _, err := os.Stat(filepath.Join(outDir, "assets", "ssh-hostkeys.json")); err != nil {
			t.Fatalf("missing exported ssh-hostkeys.json: %v", err)
		}
		if _, err := os.Stat(filepath.Join(outDir, "assets", "images", "huge.tar")); !os.IsNotExist(err) {
			t.Fatalf("images/ must not be exported into assets/")
		}

		// Symlinks inside exported asset directories must be rejected.
		if err := os.Symlink("/etc/hosts", filepath.Join(logoDir, "link.png")); err != nil {
			t.Fatal(err)
		}
		if _, err := SnapshotSQLiteDataDirWith(context.Background(), dataDir, filepath.Join(t.TempDir(), "snap-symlink"), SnapshotSQLiteOptions{
			SkipAuxiliary: true,
			IncludeAssets: true,
		}); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("expected symlink error, got %v", err)
		}
	})
}
