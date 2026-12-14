// Command appsnapshot regenerates the app index embedded in the server
// (internal/server/appsnapshot/index) and apps.lock, which pins it, from the
// apps repository: a local checkout (-repo, the index is built from it as
// `gpuworks app index build` does) or a published index (-index: a
// directory, a bundle, or the http(s) URL of an index.json). Each app the
// lock lists is taken at the version the lock pins, checked against the
// digest the lock records; -update takes each at the newest version the
// source offers instead and records it. Each app's "preinstall" (absent
// reads as true) is written out for every app and the lock is copied into
// the snapshot, where the server reads which apps it preinstalls. An app
// added to the lock by hand with only its name (and "preinstall": false
// when the server should only offer it) is pinned at the source's newest
// version. Nothing else reads the network: the build embeds the committed
// files.
//
// Regenerating is reproducible: the same checkout (or index) and lock give
// byte-identical files. Built from a checkout, the lock keeps the index name
// it already records (the name of the apps repository, not of the directory
// it is checked out in, so a worktree named otherwise changes nothing); only
// a lock without one takes the directory's name. The index is stamped with
// the checkout's last commit time, and so is a version the checkout adds,
// but a version the current snapshot already holds with the same compose
// file (same app, version and sha256) keeps the released_at it was first
// published with.
//
//	go run ./scripts/appsnapshot -repo ../gpuworks-app-references -update
//	go run ./scripts/appsnapshot -index https://apps.example/index.json
//	go run ./scripts/appsnapshot -check
package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/appindex"
	"gpuworks.ai/gpuworks/internal/server/apprepo"
)

func main() {
	repo := flag.String("repo", "", "a local checkout of the apps repository to build the index from")
	index := flag.String("index", "", "a published index: a directory, a bundle, or the URL of an index.json")
	lockPath := flag.String("lock", "apps.lock", "the lock file")
	out := flag.String("out", filepath.Join("internal", "server", "appsnapshot", "index"), "the embedded index directory")
	update := flag.Bool("update", false, "take each locked app at the newest version the source offers")
	check := flag.Bool("check", false, "only check the embedded index against the lock")
	flag.Parse()
	if err := run(*repo, *index, *lockPath, *out, *update, *check); err != nil {
		fmt.Fprintln(os.Stderr, "appsnapshot:", err)
		os.Exit(1)
	}
}

func run(repo, index, lockPath, out string, update, check bool) error {
	known := accelerator.KnownVendors()
	raw, err := os.ReadFile(lockPath)
	if err != nil {
		return err
	}
	lock, err := appindex.ParseLock(raw)
	if err != nil {
		return err
	}
	if check {
		if _, err := appindex.CheckSnapshot(os.DirFS(out), lock, known); err != nil {
			return err
		}
		fmt.Println(out + ": matches " + lockPath)
		return nil
	}
	var files fs.FS
	switch {
	case repo != "" && index == "":
		opt := appindex.BuildOptions{Known: known, Only: lock.Names()}
		if at, err := commitTime(repo); err == nil {
			opt.Now = at
		}
		built, _, err := appindex.Build(repo, opt)
		if err != nil {
			return err
		}
		files = built
		// The checkout is recorded by the name the lock already gives the
		// index (the directory's name only when it has none), with its
		// commit.
		if lock.Index == "" {
			abs, _ := filepath.Abs(repo)
			lock.Index = filepath.Base(abs)
		}
		lock.Source = commitOf(repo)
	case index != "" && repo == "":
		if files, err = openIndex(index); err != nil {
			return err
		}
		lock.Index, lock.Source = index, ""
	default:
		return fmt.Errorf("give -repo or -index (or -check)")
	}
	if update {
		for i := range lock.Apps {
			lock.Apps[i].Version, lock.Apps[i].ComposeSHA256 = "", ""
		}
	}
	snap, pinned, err := appindex.Pin(files, lock, known)
	if err != nil {
		return err
	}
	if err := keepReleaseDates(snap, out); err != nil {
		return err
	}
	if err := os.RemoveAll(out); err != nil {
		return err
	}
	if err := appindex.WriteDir(out, snap); err != nil {
		return err
	}
	data, err := appindex.MarshalLock(pinned)
	if err != nil {
		return err
	}
	if err := os.WriteFile(lockPath, data, 0o644); err != nil {
		return err
	}
	for _, a := range pinned.Apps {
		fmt.Printf("%s %s %s\n", a.Name, a.Version, a.ComposeSHA256)
	}
	return nil
}

// keepReleaseDates gives each version of snap that the snapshot in out
// already holds with the same compose file the released_at it has there, so
// regenerating does not move the release date of a version that did not
// change. A missing or unreadable previous snapshot keeps nothing.
func keepReleaseDates(snap appindex.MemFS, out string) error {
	prev := previousSnapshot(out)
	if prev == nil {
		return nil
	}
	x, err := appindex.Parse(snap[appindex.FileName])
	if err != nil {
		return err
	}
	changed := false
	for i := range x.Apps {
		old, ok := prev.Find(x.Apps[i].Name)
		if !ok {
			continue
		}
		for j := range x.Apps[i].Versions {
			v := &x.Apps[i].Versions[j]
			was, ok := old.Find(v.Version)
			if !ok || was.Compose.SHA256 != v.Compose.SHA256 || was.ReleasedAt.Equal(v.ReleasedAt) {
				continue
			}
			v.ReleasedAt = was.ReleasedAt
			changed = true
		}
	}
	if !changed {
		return nil
	}
	data, err := appindex.Marshal(x)
	if err != nil {
		return err
	}
	snap[appindex.FileName] = data
	return nil
}

// previousSnapshot is the index the snapshot in out holds (nil when it is
// missing or unreadable).
func previousSnapshot(out string) *appindex.Index {
	data, err := os.ReadFile(filepath.Join(out, appindex.FileName))
	if err != nil {
		return nil
	}
	prev, err := appindex.Parse(data)
	if err != nil {
		return nil
	}
	return prev
}

// openIndex reads a published index: a directory, a bundle, or a URL.
func openIndex(src string) (fs.FS, error) {
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		return apprepo.Fetch(ctx, &http.Client{Timeout: 2 * time.Minute}, src)
	}
	info, err := os.Stat(src)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return os.DirFS(src), nil
	}
	f, err := os.Open(src)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return appindex.ReadBundle(f)
}

// commitOf is the checkout's commit, with "-dirty" when it has changes;
// "" when it is not a git checkout.
func commitOf(dir string) string {
	head, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	commit := strings.TrimSpace(string(head))
	if status, err := exec.Command("git", "-C", dir, "status", "--porcelain").Output(); err == nil && len(strings.TrimSpace(string(status))) > 0 {
		commit += "-dirty"
	}
	return commit
}

// commitTime is the checkout's last commit time, which stamps the index so
// the same checkout gives the same files.
func commitTime(dir string) (time.Time, error) {
	out, err := exec.Command("git", "-C", dir, "log", "-1", "--format=%ct").Output()
	if err != nil {
		return time.Time{}, err
	}
	sec, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(sec, 0), nil
}
