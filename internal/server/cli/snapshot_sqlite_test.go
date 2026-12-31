package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestRunSnapshotSQLiteJSONAndHuman(t *testing.T) {
	dataDir := t.TempDir()
	st, err := store.OpenWith(filepath.Join(dataDir, "gpuworks.db"), bus.New(), store.OpenOptions{})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	if err := os.WriteFile(filepath.Join(dataDir, "master.key"), []byte(strings.Repeat("a", 64)), 0o600); err != nil {
		t.Fatalf("write master.key: %v", err)
	}

	out1 := filepath.Join(t.TempDir(), "snap-json")
	var stdout, stderr bytes.Buffer
	if err := runSnapshotSQLite(context.Background(), []string{"--data", dataDir, "--out", out1, "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("runSnapshotSQLite json: %v (stderr=%s)", err, stderr.String())
	}
	var snap store.SQLiteDataSnapshot
	if err := json.Unmarshal(stdout.Bytes(), &snap); err != nil {
		t.Fatalf("unmarshal json: %v (raw=%q)", err, stdout.String())
	}
	if snap.OutDir != out1 || snap.DatabaseBytes <= 0 {
		t.Fatalf("unexpected json snapshot: %+v", snap)
	}

	out2 := filepath.Join(t.TempDir(), "snap-text")
	stdout.Reset()
	stderr.Reset()
	if err := runSnapshotSQLite(context.Background(), []string{"--data", dataDir, "--out", out2}, &stdout, &stderr); err != nil {
		t.Fatalf("runSnapshotSQLite text: %v", err)
	}
	if !strings.Contains(stdout.String(), "source server was not stopped") {
		t.Fatalf("unexpected text output:\n%s", stdout.String())
	}

	if err := os.WriteFile(filepath.Join(dataDir, "ssh-hostkeys.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out3 := filepath.Join(t.TempDir(), "snap-assets")
	stdout.Reset()
	stderr.Reset()
	if err := runSnapshotSQLite(context.Background(), []string{"--data", dataDir, "--out", out3, "--include-assets"}, &stdout, &stderr); err != nil {
		t.Fatalf("runSnapshotSQLite --include-assets: %v (stderr=%s)", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "assets-manifest.json") {
		t.Fatalf("expected assets-manifest.json in output:\n%s", stdout.String())
	}
}
