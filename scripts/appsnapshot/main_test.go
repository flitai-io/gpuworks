package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	repo := filepath.Join(dir, "gpuworks-app-references")
	writeFile(t, filepath.Join(repo, "acceptance", "compose.yaml"), app("acceptance", "0.4.0"))
	writeFile(t, filepath.Join(repo, "finetune", "compose.yaml"), app("finetune", "0.1.0"))
	writeFile(t, filepath.Join(repo, "other", "compose.yaml"), app("other", "1.0.0"))
	lockPath, out := filepath.Join(dir, "apps.lock"), filepath.Join(dir, "index")
	writeFile(t, lockPath, `{"index":"gpuworks-app-references","serial":0,"apps":[{"name":"acceptance"},{"name":"finetune","preinstall":false}]}`)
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

// commitAll commits everything in repo at the given time, so the index the
// checkout builds is stamped with it.
func commitAll(t *testing.T, repo string, at time.Time) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	stamp := at.UTC().Format(time.RFC3339)
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "apps"},
	} {
		if args[0] == "init" {
			if _, err := os.Stat(filepath.Join(repo, ".git")); err == nil {
				continue
			}
		}
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+stamp, "GIT_COMMITTER_DATE="+stamp)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

func readFiles(t *testing.T, lockPath, out string) map[string]string {
	t.Helper()
	files := map[string]string{}
	add := func(path string) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = string(data)
	}
	add(lockPath)
	if err := filepath.WalkDir(out, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		add(path)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

func releasedAt(t *testing.T, out, name string) time.Time {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(out, appindex.FileName))
	if err != nil {
		t.Fatal(err)
	}
	x, err := appindex.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := x.Find(name)
	if !ok || len(a.Versions) != 1 {
		t.Fatalf("index.json has no single version of %s: %s", name, data)
	}
	return a.Versions[0].ReleasedAt
}

// Regenerating from the same checkout gives byte-identical files, and a
// checkout in a directory named otherwise keeps the index name the lock
// records.
func TestRegeneratingTheSnapshotIsReproducible(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "gpuworks-app-references-ws")
	writeFile(t, filepath.Join(repo, "acceptance", "compose.yaml"), app("acceptance", "0.4.0"))
	writeFile(t, filepath.Join(repo, "finetune", "compose.yaml"), app("finetune", "0.1.0"))
	commitAll(t, repo, time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC))
	lockPath, out := filepath.Join(dir, "apps.lock"), filepath.Join(dir, "index")
	writeFile(t, lockPath, `{"index":"gpuworks-app-references","serial":0,"apps":[{"name":"acceptance"},{"name":"finetune","preinstall":false}]}`)
	if err := run(repo, "", lockPath, out, true, false); err != nil {
		t.Fatal(err)
	}
	first := readFiles(t, lockPath, out)
	if err := run(repo, "", lockPath, out, true, false); err != nil {
		t.Fatal(err)
	}
	second := readFiles(t, lockPath, out)
	if len(first) != len(second) {
		t.Fatalf("files %d then %d", len(first), len(second))
	}
	for path, data := range first {
		if second[path] != data {
			t.Fatalf("%s changed on the second run:\n%s\n---\n%s", path, data, second[path])
		}
	}
	raw, _ := os.ReadFile(lockPath)
	lock, err := appindex.ParseLock(raw)
	if err != nil || lock.Index != "gpuworks-app-references" {
		t.Fatalf("lock = %s %v, want the index name it recorded", raw, err)
	}
	// A lock that records no index name takes the directory's.
	writeFile(t, lockPath, `{"serial":0,"apps":[{"name":"acceptance"}]}`)
	if err := run(repo, "", lockPath, out, true, false); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(lockPath)
	if lock, err = appindex.ParseLock(raw); err != nil || lock.Index != "gpuworks-app-references-ws" {
		t.Fatalf("lock = %s %v, want the directory's name", raw, err)
	}
}

// A version the snapshot already holds with the same compose file keeps its
// released_at when the checkout moves on; a new version of another app is
// stamped with the new commit's time.
func TestAnUnchangedVersionKeepsItsReleaseDate(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "gpuworks-app-references")
	writeFile(t, filepath.Join(repo, "acceptance", "compose.yaml"), app("acceptance", "0.4.0"))
	writeFile(t, filepath.Join(repo, "finetune", "compose.yaml"), app("finetune", "0.1.0"))
	firstAt := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	commitAll(t, repo, firstAt)
	lockPath, out := filepath.Join(dir, "apps.lock"), filepath.Join(dir, "index")
	writeFile(t, lockPath, `{"index":"gpuworks-app-references","serial":0,"apps":[{"name":"acceptance"},{"name":"finetune"}]}`)
	if err := run(repo, "", lockPath, out, true, false); err != nil {
		t.Fatal(err)
	}
	if got := releasedAt(t, out, "acceptance"); !got.Equal(firstAt) {
		t.Fatalf("acceptance released_at = %s, want %s", got, firstAt)
	}
	writeFile(t, filepath.Join(repo, "finetune", "compose.yaml"), app("finetune", "0.2.0"))
	secondAt := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	commitAll(t, repo, secondAt)
	if err := run(repo, "", lockPath, out, true, false); err != nil {
		t.Fatal(err)
	}
	if got := releasedAt(t, out, "acceptance"); !got.Equal(firstAt) {
		t.Fatalf("unchanged acceptance 0.4.0 released_at = %s, want %s", got, firstAt)
	}
	if got := releasedAt(t, out, "finetune"); !got.Equal(secondAt) {
		t.Fatalf("new finetune 0.2.0 released_at = %s, want %s", got, secondAt)
	}
	if err := run("", "", lockPath, out, false, true); err != nil {
		t.Fatalf("check: %v", err)
	}
}
