//go:build linux && dqlite

package app

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/materialsync"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// GWKS-1167. A settled same-length mismatched data-tier consumer file with no
// holder online is hashed once on the first full sync and 0 times on the
// second and third passes while its (dev, ino, size, mtime, ctime) stay
// unchanged. Changing its metadata or replacing its inode invalidates the
// memoized entry and triggers a clean re-check.
func TestMaterialCompletionMemoizesSameLengthMismatchAcrossPasses(t *testing.T) {
	f := newCompletionFixture(t)
	valid := []byte("verified offline image payload!!")
	mismatched := []byte("CORRUPT! offline image payload!!")
	if len(valid) != len(mismatched) {
		t.Fatalf("fixture lengths differ: %d vs %d", len(valid), len(mismatched))
	}
	key := f.image(t, "big.tar", valid)
	f.writeConsumer(t, "big.tar", mismatched)
	f.settle(t, "big.tar")

	var hashes atomic.Int64
	env := f.io()
	env.onConsumerHash = func(relPath string) {
		if relPath == "images/big.tar" {
			hashes.Add(1)
		}
	}

	var c materialCompletion
	// Pass 1: hashes consumer once, sees mismatch, no holder online -> leaves file untouched.
	res1, err := c.completeMaterials(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	if hashes.Load() != 1 {
		t.Fatalf("pass 1 consumer hashes = %d, want 1", hashes.Load())
	}
	if len(res1.Missing) != 1 || !errors.Is(res1.Missing[0].Err, errMaterialConsumerDiffers) {
		t.Fatalf("pass 1 missing = %+v, want errMaterialConsumerDiffers", res1.Missing)
	}
	if got, err := os.ReadFile(f.consumer("big.tar")); err != nil || !bytes.Equal(got, mismatched) {
		t.Fatalf("consumer file altered with no holder online: %q, %v", got, err)
	}

	// Pass 2 and Pass 3: 0 re-hashes while metadata is unchanged.
	for pass := 2; pass <= 3; pass++ {
		res, err := c.completeMaterials(t.Context(), env)
		if err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		if hashes.Load() != 1 {
			t.Fatalf("pass %d consumer hashes = %d, want 1 (0 re-hashes)", pass, hashes.Load())
		}
		if len(res.Missing) != 1 || !errors.Is(res.Missing[0].Err, errMaterialConsumerDiffers) {
			t.Fatalf("pass %d missing = %+v, want errMaterialConsumerDiffers", pass, res.Missing)
		}
		if res.Steps[materialsync.StepRepair] != 1 {
			t.Fatalf("pass %d steps = %v, want StepRepair=1", pass, res.Steps)
		}
	}

	// Changing mtime/ctime forces a re-check cleanly.
	older := time.Now().Add(-3 * materialFullSyncInterval(0))
	if err := os.Chtimes(f.consumer("big.tar"), older, older); err != nil {
		t.Fatal(err)
	}
	if _, err := c.completeMaterials(t.Context(), env); err != nil {
		t.Fatal(err)
	}
	if hashes.Load() != 2 {
		t.Fatalf("after chtimes consumer hashes = %d, want 2", hashes.Load())
	}

	// Replacing the file with valid content (new inode/mtime) re-checks and succeeds!
	tmp := f.consumer("big.tar") + ".replacement"
	if err := os.WriteFile(tmp, valid, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, f.consumer("big.tar")); err != nil {
		t.Fatal(err)
	}
	f.settle(t, "big.tar")
	resFixed, err := c.completeMaterials(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	if hashes.Load() != 3 {
		t.Fatalf("after replacement consumer hashes = %d, want 3", hashes.Load())
	}
	if len(resFixed.Missing) != 0 {
		t.Fatalf("after replacement missing = %+v, want none", resFixed.Missing)
	}
	if got, err := os.ReadFile(f.copyPath(key)); err != nil || !bytes.Equal(got, valid) {
		t.Fatalf("canonical copy = %q, %v; want valid bytes", got, err)
	}

	// Subsequent pass with matching file also does 0 re-hashes.
	if _, err := c.completeMaterials(t.Context(), env); err != nil {
		t.Fatal(err)
	}
	if hashes.Load() != 3 {
		t.Fatalf("steady-state pass consumer hashes = %d, want 3 (0 re-hashes)", hashes.Load())
	}

	// Eviction when item leaves the wanted set.
	if err := f.st.DB().Unscoped().Where("image_ref = ?", "completion:big.tar").Delete(&store.Image{}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := c.completeMaterials(t.Context(), env); err != nil {
		t.Fatal(err)
	}
	if c.consumerCache.Len() != 0 {
		t.Fatalf("consumerCache len after row deletion = %d, want 0", c.consumerCache.Len())
	}
}

// GWKS-1167. Once a peer holder comes online with verified bytes, completion
// fetches them into the canonical copy, quarantines the settled mismatched
// consumer file (preserving its bytes), and installs the verified bytes at the
// consumer path without re-hashing the mismatched file.
func TestMaterialCompletionQuarantinesAndRepairsOnceHolderProvidesVerifiedBytes(t *testing.T) {
	f := newCompletionFixture(t)
	valid := []byte("valid image payload from holder!")
	mismatched := []byte("WRONG image payload on consumer!")
	key := f.image(t, "repair.tar", valid)
	f.writeConsumer(t, "repair.tar", mismatched)
	f.settle(t, "repair.tar")

	var hashes atomic.Int64
	env := f.io()
	env.onConsumerHash = func(relPath string) {
		if relPath == "images/repair.tar" {
			hashes.Add(1)
		}
	}

	var c materialCompletion
	// Pass 1: holder offline -> hash once, do not quarantine.
	res1, err := c.completeMaterials(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	if len(res1.Missing) != 1 || len(res1.Quarantined) != 0 || hashes.Load() != 1 {
		t.Fatalf("pass 1: missing=%+v quarantined=%+v hashes=%d", res1.Missing, res1.Quarantined, hashes.Load())
	}
	if _, err := os.Stat(filepath.Join(f.root, materialQuarantineDirectory)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("quarantine dir created when no holder was online: %v", err)
	}

	// Pass 2: holder comes online with verified bytes -> 0 consumer re-hashes, quarantine & repair!
	f.fetched[key] = valid
	res2, err := c.completeMaterials(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	if hashes.Load() != 1 {
		t.Fatalf("pass 2 consumer hashes = %d, want 1 (cache hit before repair)", hashes.Load())
	}
	if len(res2.Missing) != 0 {
		t.Fatalf("pass 2 missing = %+v, want none after repair", res2.Missing)
	}
	if len(res2.Quarantined) != 1 {
		t.Fatalf("pass 2 quarantined = %+v, want 1", res2.Quarantined)
	}
	q := res2.Quarantined[0]
	if q.Class != MaterialOfflineImage || q.OriginalPath != "images/repair.tar" || q.Digest != key || !strings.HasPrefix(q.QuarantinePath, "material-quarantine/offline-image/") {
		t.Fatalf("quarantined record = %+v, unexpected fields", q)
	}

	// Quarantined file preserves the original mismatched bytes.
	if got, err := os.ReadFile(filepath.Join(f.root, filepath.FromSlash(q.QuarantinePath))); err != nil || !bytes.Equal(got, mismatched) {
		t.Fatalf("quarantined bytes = %q, %v; want %q", got, err, mismatched)
	}
	// Consumer path and canonical copy now hold verified bytes and are indexed.
	for _, p := range []string{f.consumer("repair.tar"), f.copyPath(key)} {
		if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, valid) {
			t.Fatalf("%s = %q, %v; want verified bytes", p, got, err)
		}
	}
	if f.indexedKeys(t)[key] == "" {
		t.Fatal("repaired canonical copy was not indexed")
	}

	// Pass 3: steady state does 0 consumer hashes and 0 holder fetches.
	f.asked = nil
	res3, err := c.completeMaterials(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	if hashes.Load() != 1 || len(f.asked) != 0 || len(res3.Missing) != 0 || len(res3.Quarantined) != 0 {
		t.Fatalf("pass 3: hashes=%d asked=%v missing=%+v quarantined=%+v", hashes.Load(), f.asked, res3.Missing, res3.Quarantined)
	}
}

// GWKS-1167. When this member already holds verified bytes in its local
// canonical copy, completion quarantines both same-length and different-length
// settled mismatched consumer files and installs the verified bytes without
// asking any peer holder.
func TestMaterialCompletionRepairsFromVerifiedLocalCanonicalCopy(t *testing.T) {
	f := newCompletionFixture(t)
	sameValid := []byte("canonical copy valid same-length")
	sameBad := []byte("CORRUPTED copy bytes same-length")
	diffValid := []byte("canonical copy valid diff-length")
	diffBad := []byte("short")

	sameKey := f.image(t, "same.tar", sameValid)
	diffKey := f.image(t, "diff.tar", diffValid)
	f.writeCopy(t, sameKey)
	f.writeCopy(t, diffKey)
	f.writeConsumer(t, "same.tar", sameBad)
	f.writeConsumer(t, "diff.tar", diffBad)
	f.settle(t, "same.tar", "diff.tar")

	var c materialCompletion
	res, err := c.completeMaterials(t.Context(), f.io())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.asked) != 0 {
		t.Fatalf("asked holders %v when local canonical copies were valid", f.asked)
	}
	if len(res.Missing) != 0 || len(res.Quarantined) != 2 {
		t.Fatalf("missing=%+v quarantined=%+v, want 0 missing and 2 quarantined", res.Missing, res.Quarantined)
	}
	for name, want := range map[string][]byte{"same.tar": sameValid, "diff.tar": diffValid} {
		if got, err := os.ReadFile(f.consumer(name)); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("consumer %s = %q, %v; want %q", name, got, err, want)
		}
	}
	wantQuarantined := map[string][]byte{"images/same.tar": sameBad, "images/diff.tar": diffBad}
	for _, q := range res.Quarantined {
		want, ok := wantQuarantined[q.OriginalPath]
		if !ok {
			t.Fatalf("unexpected quarantined path %q", q.OriginalPath)
		}
		if got, err := os.ReadFile(filepath.Join(f.root, filepath.FromSlash(q.QuarantinePath))); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("quarantine %s = %q, %v; want %q", q.QuarantinePath, got, err, want)
		}
	}
}

// GWKS-1167. If the local canonical copy is ALSO corrupt, completion never
// quarantines the consumer file using corrupt bytes: it removes the corrupt
// canonical copy and falls back to a peer holder (or leaves the consumer file
// untouched when no holder is online).
func TestMaterialCompletionDoesNotQuarantineWhenLocalCanonicalCopyIsCorrupt(t *testing.T) {
	f := newCompletionFixture(t)
	valid := []byte("verified bytes held by peer")
	badConsumer := []byte("corrupted consumer bytes!!!")
	badCopy := []byte("corrupted canonical bytes!!")
	key := f.image(t, "both-bad.tar", valid)
	f.writeCopy(t, key)
	if err := os.WriteFile(f.copyPath(key), badCopy, 0o600); err != nil {
		t.Fatal(err)
	}
	f.writeConsumer(t, "both-bad.tar", badConsumer)
	f.settle(t, "both-bad.tar")

	var c materialCompletion
	// Pass 1: no holder online -> corrupt canonical copy removed, consumer file NOT quarantined.
	res1, err := c.completeMaterials(t.Context(), f.io())
	if err != nil {
		t.Fatal(err)
	}
	if len(res1.Quarantined) != 0 || len(res1.Missing) != 1 || !errors.Is(res1.Missing[0].Err, errMaterialConsumerDiffers) {
		t.Fatalf("pass 1: quarantined=%+v missing=%+v", res1.Quarantined, res1.Missing)
	}
	if got, err := os.ReadFile(f.consumer("both-bad.tar")); err != nil || !bytes.Equal(got, badConsumer) {
		t.Fatalf("consumer altered despite corrupt local copy and no holder: %q, %v", got, err)
	}

	// Pass 2: holder provides verified bytes -> quarantined and repaired.
	f.fetched[key] = valid
	res2, err := c.completeMaterials(t.Context(), f.io())
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Missing) != 0 || len(res2.Quarantined) != 1 {
		t.Fatalf("pass 2: missing=%+v quarantined=%+v", res2.Missing, res2.Quarantined)
	}
	if got, err := os.ReadFile(f.consumer("both-bad.tar")); err != nil || !bytes.Equal(got, valid) {
		t.Fatalf("consumer after peer recovery = %q, %v; want %q", got, err, valid)
	}
}

// GWKS-1167. A file whose mtime is within the active-write grace window is
// never quarantined and never cached as permanently mismatched, even when a
// verified copy is already available locally or from a holder.
func TestMaterialCompletionNeverQuarantinesOrCachesRecentWritingFiles(t *testing.T) {
	f := newCompletionFixture(t)
	sameValid := []byte("active write same-length content")
	sameBad := []byte("ACTIVE WRITE in progress bytes!!")
	diffValid := []byte("active write diff-length content")
	diffBad := []byte("partial")

	sameKey := f.image(t, "writing-same.tar", sameValid)
	diffKey := f.image(t, "writing-diff.tar", diffValid)
	f.writeCopy(t, sameKey)
	f.writeCopy(t, diffKey)
	f.writeConsumer(t, "writing-same.tar", sameBad)
	f.writeConsumer(t, "writing-diff.tar", diffBad)
	// Deliberately NOT settled: mtime is now (within active-write grace window).

	var hashes atomic.Int64
	env := f.io()
	env.onConsumerHash = func(relPath string) {
		if relPath == "images/writing-same.tar" {
			hashes.Add(1)
		}
	}

	var c materialCompletion
	for pass := 1; pass <= 2; pass++ {
		res, err := c.completeMaterials(t.Context(), env)
		if err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		if len(res.Quarantined) != 0 {
			t.Fatalf("pass %d quarantined recent files: %+v", pass, res.Quarantined)
		}
		if len(res.Missing) != 2 {
			t.Fatalf("pass %d missing = %+v, want 2 writing files", pass, res.Missing)
		}
		for _, m := range res.Missing {
			if !errors.Is(m.Err, errMaterialConsumerWriting) {
				t.Fatalf("pass %d missing %s err = %v, want errMaterialConsumerWriting", pass, m.Item.Path, m.Err)
			}
		}
	}
	// Not cached as mismatched while recent: re-checked on both passes.
	if hashes.Load() != 2 {
		t.Fatalf("recent same-length file hashes = %d, want 2 (must not be cached while writing)", hashes.Load())
	}
	if c.consumerCache.Len() != 0 {
		t.Fatalf("consumerCache len for writing files = %d, want 0", c.consumerCache.Len())
	}

	// Once settled, both are quarantined and repaired cleanly.
	f.settle(t, "writing-same.tar", "writing-diff.tar")
	res3, err := c.completeMaterials(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	if len(res3.Missing) != 0 || len(res3.Quarantined) != 2 {
		t.Fatalf("settled pass: missing=%+v quarantined=%+v, want 0 missing and 2 quarantined", res3.Missing, res3.Quarantined)
	}
}

// GWKS-1167. Symlinks at a consumer path (external, internal or dangling) and
// symlinked parent directories are never followed, hashed or quarantined.
func TestMaterialCompletionNeverFollowsOrQuarantinesSymlinks(t *testing.T) {
	f := newCompletionFixture(t)
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	outsideBody := []byte("outside-target-must-not-be-moved")
	if err := os.WriteFile(outsideFile, outsideBody, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * materialFullSyncInterval(0))
	if err := os.Chtimes(outsideFile, old, old); err != nil {
		t.Fatal(err)
	}

	valid := []byte("valid bytes of same length 32!!!")
	if len(valid) != len(outsideBody) {
		t.Fatalf("length mismatch %d vs %d", len(valid), len(outsideBody))
	}
	extKey := f.image(t, "ext-link.tar", valid)
	f.writeCopy(t, extKey)
	intKey := f.image(t, "int-link.tar", valid)
	f.writeCopy(t, intKey)
	danglingKey := f.image(t, "dangling-link.tar", valid)
	f.writeCopy(t, danglingKey)

	internalTarget := filepath.Join(f.root, "images", "other-target.tar")
	if err := os.MkdirAll(filepath.Join(f.root, "images"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(internalTarget, outsideBody, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(internalTarget, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, f.consumer("ext-link.tar")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(internalTarget, f.consumer("int-link.tar")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outsideDir, "does-not-exist"), f.consumer("dangling-link.tar")); err != nil {
		t.Fatal(err)
	}

	var hashes atomic.Int64
	env := f.io()
	env.onConsumerHash = func(string) { hashes.Add(1) }

	var c materialCompletion
	res, err := c.completeMaterials(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	if hashes.Load() != 0 {
		t.Fatalf("hashed symlink target %d times, want 0", hashes.Load())
	}
	if len(res.Quarantined) != 0 {
		t.Fatalf("quarantined symlinks: %+v", res.Quarantined)
	}
	if len(res.Missing) != 3 {
		t.Fatalf("missing = %+v, want all 3 symlink paths rejected", res.Missing)
	}
	// External and internal targets and symlinks themselves remain completely untouched.
	for _, target := range []string{outsideFile, internalTarget} {
		if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, outsideBody) {
			t.Fatalf("symlink target %s modified or removed: %q, %v", target, got, err)
		}
	}
	if info, err := os.Lstat(f.consumer("ext-link.tar")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink was altered: %v, %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(f.root, materialQuarantineDirectory)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("quarantine dir created for symlinks: %v", err)
	}

	// Also verify a symlinked parent directory (images -> outsideDir) is rejected without following.
	fParent := newCompletionFixture(t)
	parentKey := fParent.image(t, "secret.txt", valid)
	fParent.writeCopy(t, parentKey)
	if err := os.Symlink(outsideDir, filepath.Join(fParent.root, "images")); err != nil {
		t.Fatal(err)
	}
	var cParent materialCompletion
	resParent, err := cParent.completeMaterials(t.Context(), fParent.io())
	if err != nil {
		t.Fatal(err)
	}
	if len(resParent.Quarantined) != 0 || len(resParent.Missing) != 1 {
		t.Fatalf("symlinked parent: quarantined=%+v missing=%+v, want 0 quarantined and 1 missing", resParent.Quarantined, resParent.Missing)
	}
	if got, err := os.ReadFile(outsideFile); err != nil || !bytes.Equal(got, outsideBody) {
		t.Fatalf("outside target touched through symlinked parent: %q, %v", got, err)
	}
}

// GWKS-1167. Quarantine retention is bounded by both file count and total byte
// cap, evicting the oldest quarantined files while always retaining the newly
// quarantined file.
func TestMaterialQuarantinePruningEnforcesCountAndByteCaps(t *testing.T) {
	f := newCompletionFixture(t)
	var c materialCompletion
	env := f.io()
	env.quarantineLimits = materialQuarantineLimits{maxFiles: 2, maxBytes: 80}

	var quarantinedPaths []string
	for i := range 4 {
		name := fmt.Sprintf("img-%d.tar", i)
		valid := []byte(fmt.Sprintf("valid-image-payload-%02d-1234567890", i))
		bad := []byte(fmt.Sprintf("BAD!!-image-payload-%02d-1234567890", i))
		key := f.image(t, name, valid)
		f.writeCopy(t, key)
		f.writeConsumer(t, name, bad)
		f.settle(t, name)
		res, err := c.completeMaterials(t.Context(), env)
		if err != nil {
			t.Fatalf("iter %d: %v", i, err)
		}
		if len(res.Quarantined) != 1 {
			t.Fatalf("iter %d quarantined = %+v, want 1", i, res.Quarantined)
		}
		quarantinedPaths = append(quarantinedPaths, res.Quarantined[0].QuarantinePath)
		time.Sleep(5 * time.Millisecond)
	}

	entries, err := os.ReadDir(filepath.Join(f.root, materialQuarantineDirectory, string(MaterialOfflineImage)))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("quarantine retained %d files, want maxFiles=2", len(entries))
	}
	// The newest quarantined file must always remain.
	newest := filepath.Join(f.root, filepath.FromSlash(quarantinedPaths[len(quarantinedPaths)-1]))
	if _, err := os.Lstat(newest); err != nil {
		t.Fatalf("newest quarantined file missing: %v", err)
	}
	// The oldest quarantined file must have been pruned.
	oldest := filepath.Join(f.root, filepath.FromSlash(quarantinedPaths[0]))
	if _, err := os.Lstat(oldest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oldest quarantined file still present: %v", err)
	}

	// A single large file exceeding maxBytes is still preserved (never deleted immediately),
	// while older files are evicted.
	bigValid := bytes.Repeat([]byte("V"), 200)
	bigBad := bytes.Repeat([]byte("B"), 200)
	bigKey := f.image(t, "huge.tar", bigValid)
	f.writeCopy(t, bigKey)
	f.writeConsumer(t, "huge.tar", bigBad)
	f.settle(t, "huge.tar")
	res, err := c.completeMaterials(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Quarantined) != 1 {
		t.Fatalf("huge quarantined = %+v, want 1", res.Quarantined)
	}
	entries, err = os.ReadDir(filepath.Join(f.root, materialQuarantineDirectory, string(MaterialOfflineImage)))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(res.Quarantined[0].QuarantinePath) {
		t.Fatalf("after oversized quarantine entries = %v, want only %s", entries, filepath.Base(res.Quarantined[0].QuarantinePath))
	}
}

// GWKS-1167. completeMaterialsLogged emits a structured WARN log carrying
// MATERIAL_CONSUMER_QUARANTINED and original_path, quarantine_path, class and
// digest when a mismatched data-tier file is quarantined and repaired.
func TestMaterialCompletionLoggedEmitsCodedQuarantineWarning(t *testing.T) {
	f := newCompletionFixture(t)
	valid := []byte("logged repair valid bytes!")
	bad := []byte("logged repair WRONG bytes!")
	key := f.image(t, "logged.tar", valid)
	f.writeCopy(t, key)
	f.writeConsumer(t, "logged.tar", bad)
	f.settle(t, "logged.tar")

	var out bytes.Buffer
	a := &App{
		cfg:   Config{DataDir: f.root},
		store: f.st,
		log:   slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}
	a.completeMaterialsLogged(t.Context(), nil, completionSelf)

	logged := out.String()
	for _, want := range []string{
		"level=WARN",
		"code=" + messages.ErrorMaterialConsumerQuarantined,
		"original_path=images/logged.tar",
		"quarantine_path=material-quarantine/offline-image/",
		"class=offline-image",
		"digest=" + key,
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("completeMaterialsLogged output missing %q:\n%s", want, logged)
		}
	}
	if got, err := os.ReadFile(f.consumer("logged.tar")); err != nil || !bytes.Equal(got, valid) {
		t.Fatalf("consumer after completeMaterialsLogged = %q, %v; want valid bytes", got, err)
	}
	// Ensure no leftover missing gaps remain.
	snap := a.currentMaterialCompletion().gaps.Snapshot(time.Now())
	if len(snap.Missing) != 0 {
		t.Fatalf("gaps after repair = %+v, want empty", snap.Missing)
	}
	// Verify no duplicate repair on next pass.
	out.Reset()
	a.completeMaterialsLogged(t.Context(), nil, completionSelf)
	if strings.Contains(out.String(), messages.ErrorMaterialConsumerQuarantined) {
		t.Fatalf("unexpected second quarantine warning:\n%s", out.String())
	}
}
