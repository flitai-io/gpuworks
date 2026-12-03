package appindex

import (
	"strings"
	"testing"
)

// preinstall reads apps.lock's per-app field: absent is true (a lock
// written before the field preinstalls every app), present is taken as
// written, and anything but a boolean is refused.
func TestLockReadsPreinstall(t *testing.T) {
	l, err := ParseLock([]byte(`{"index":"x","serial":1,"apps":[` +
		`{"name":"acceptance","version":"0.4.0","compose_sha256":"` + strings.Repeat("a", 64) + `"},` +
		`{"name":"evalscope","version":"1.0.0","compose_sha256":"` + strings.Repeat("b", 64) + `","preinstall":true},` +
		`{"name":"finetune","preinstall":false}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !l.Apps[0].Preinstalled() || l.Apps[0].Preinstall != nil || !l.Apps[1].Preinstalled() || l.Apps[2].Preinstalled() {
		t.Fatalf("preinstall = %+v", l.Apps)
	}
	if got := l.NotPreinstalled(); len(got) != 1 || !got["finetune"] {
		t.Fatalf("not preinstalled = %v", got)
	}
	for _, bad := range []string{`"no"`, `0`, `null`} {
		_, err := ParseLock([]byte(`{"index":"x","serial":1,"apps":[{"name":"a","preinstall":` + bad + `}]}`))
		if bad == `null` {
			// JSON null is the field left out.
			if err != nil {
				t.Fatalf("preinstall null: %v", err)
			}
			continue
		}
		if codeOf(t, err) != CodeInvalid {
			t.Fatalf("preinstall %s: %v", bad, err)
		}
	}
}

// Pinning writes every app's preinstall choice into the lock and the
// snapshot's copy of it (absent becoming true), and the snapshot check
// holds the copy to the lock: a missing copy, or one that preinstalls an
// app the lock only offers, is refused.
func TestPinCarriesPreinstallIntoTheSnapshot(t *testing.T) {
	src := t.TempDir()
	appDir(t, src, "hello", composeFile("hello", "0.2.0", ""), nil)
	appDir(t, src, "notes", composeFile("notes", "1.0.0", ""), nil)
	files, _, err := Build(src, BuildOptions{Known: known, Now: fixed})
	if err != nil {
		t.Fatal(err)
	}
	no := false
	snap, lock, err := Pin(files, &Lock{Index: "apps", Apps: []LockedApp{{Name: "hello"}, {Name: "notes", Preinstall: &no}}}, known)
	if err != nil {
		t.Fatal(err)
	}
	if lock.Apps[0].Preinstall == nil || !*lock.Apps[0].Preinstall || lock.Apps[1].Preinstall == nil || *lock.Apps[1].Preinstall {
		t.Fatalf("pinned = %+v", lock.Apps)
	}
	raw, err := MarshalLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	if string(snap[LockFileName]) != string(raw) {
		t.Fatalf("the snapshot's lock:\n%s\nwant\n%s", snap[LockFileName], raw)
	}
	if !strings.Contains(string(raw), `"name": "hello",`) || !strings.Contains(string(raw), `"preinstall": true`) || !strings.Contains(string(raw), `"preinstall": false`) {
		t.Fatalf("lock written as:\n%s", raw)
	}
	embedded, err := SnapshotLock(snap)
	if err != nil || embedded == nil || !embedded.NotPreinstalled()["notes"] || embedded.NotPreinstalled()["hello"] {
		t.Fatalf("snapshot lock = %+v %v", embedded, err)
	}
	if _, err := CheckSnapshot(snap, lock, known); err != nil {
		t.Fatal(err)
	}
	// A lock without the field reads the same as one with true.
	unset := *lock
	unset.Apps = []LockedApp{lock.Apps[0], lock.Apps[1]}
	unset.Apps[0].Preinstall = nil
	if _, err := CheckSnapshot(snap, &unset, known); err != nil {
		t.Fatalf("absent preinstall against true: %v", err)
	}
	flipped := unset
	flipped.Apps = []LockedApp{lock.Apps[0], lock.Apps[1]}
	flipped.Apps[1].Preinstall = nil
	if _, err := CheckSnapshot(snap, &flipped, known); codeOf(t, err) != CodeInvalid {
		t.Fatalf("a snapshot that offers what the lock preinstalls: %v", err)
	}
	missing := MemFS{}
	for k, v := range snap {
		if k != LockFileName {
			missing[k] = v
		}
	}
	if _, err := CheckSnapshot(missing, lock, known); codeOf(t, err) != CodeFileMissing {
		t.Fatalf("a snapshot without its lock: %v", err)
	}
	if l, err := SnapshotLock(missing); l != nil || err != nil {
		t.Fatalf("no lock in the snapshot = %+v %v", l, err)
	}
	missing[LockFileName] = []byte(`{"apps":[{"name":"x","preinstall":"no"}]}`)
	if _, err := SnapshotLock(missing); codeOf(t, err) != CodeInvalid {
		t.Fatalf("an unreadable snapshot lock: %v", err)
	}
}
