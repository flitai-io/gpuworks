package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/appindex"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func app(name, version string) string {
	return "name: " + name + "\nx-gpuworks:\n  schema: 2\n  version: \"" + version + "\"\n  title: {en: A, zh: 甲}\n  description: {en: A, zh: 甲}\n" +
		"services:\n  web:\n    image: example/" + name + ":" + version + "\n    x-gpuworks:\n      web: {}\n"
}

// An app added to apps.lock by hand with only its name and
// "preinstall": false is pinned at the checkout's version, and the lock
// and the snapshot's copy of it both keep it offered only; the apps the
// lock does not mark keep being preinstalled, now written as true. The
// check then passes, and fails once the copy is gone.
func TestTheSnapshotCarriesPreinstallFromTheLock(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "gpuworks-apps")
	writeFile(t, filepath.Join(repo, "acceptance", "compose.yaml"), app("acceptance", "0.4.0"))
	writeFile(t, filepath.Join(repo, "finetune", "compose.yaml"), app("finetune", "0.1.0"))
	writeFile(t, filepath.Join(repo, "other", "compose.yaml"), app("other", "1.0.0"))
	lockPath, out := filepath.Join(dir, "apps.lock"), filepath.Join(dir, "index")
	writeFile(t, lockPath, `{"index":"gpuworks-apps","serial":0,"apps":[{"name":"acceptance"},{"name":"finetune","preinstall":false}]}`)
	if err := run(repo, "", lockPath, out, true, false); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := appindex.ParseLock(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(lock.Apps) != 2 || lock.Apps[0].Version != "0.4.0" || !lock.Apps[0].Preinstalled() || lock.Apps[0].Preinstall == nil ||
		lock.Apps[1].Name != "finetune" || lock.Apps[1].Version != "0.1.0" || lock.Apps[1].Preinstalled() || lock.Apps[1].ComposeSHA256 == "" {
		t.Fatalf("lock = %s", raw)
	}
	embedded, err := os.ReadFile(filepath.Join(out, appindex.LockFileName))
	if err != nil || string(embedded) != string(raw) {
		t.Fatalf("the snapshot's lock = %s %v, want the lock", embedded, err)
	}
	index, err := os.ReadFile(filepath.Join(out, appindex.FileName))
	if err != nil || !strings.Contains(string(index), `"name": "finetune"`) || strings.Contains(string(index), `"other"`) {
		t.Fatalf("index.json = %s %v", index, err)
	}
	if err := run("", "", lockPath, out, false, true); err != nil {
		t.Fatalf("check: %v", err)
	}
	if err := os.Remove(filepath.Join(out, appindex.LockFileName)); err != nil {
		t.Fatal(err)
	}
	if err := run("", "", lockPath, out, false, true); err == nil {
		t.Fatal("a snapshot without its lock checks")
	}
}
