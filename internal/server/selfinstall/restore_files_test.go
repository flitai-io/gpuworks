package selfinstall

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A database larger than the limit on executables must come back whole; it
// used to be cut off at 512 MiB without an error.
func TestRestoreBringsBackADatabaseBeyondTheBinaryLimit(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	db := filepath.Join(h.layout.DataDir, "gpuworks.db")
	const tail = "the last page"
	const size = int64(maxExtractedBinaryBytes) + 4096
	f, err := os.OpenFile(db, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Sparse: only the tail takes space in the source.
	if _, err := f.WriteAt([]byte(tail), size-int64(len(tail))); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	archive, err := h.installer.createBackup(context.Background(), "v1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, db, "migrated database", 0o600)

	if err := h.installer.restoreBackup(archive); err != nil {
		t.Fatal(err)
	}
	f, err = os.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != size {
		t.Fatalf("restored database = %d bytes, want %d", info.Size(), size)
	}
	got := make([]byte, len(tail))
	if _, err := f.ReadAt(got, size-int64(len(tail))); err != nil || string(got) != tail {
		t.Fatalf("tail = %q, %v", got, err)
	}
}

// An archive that breaks off after the database has been read changes
// nothing: neither the database nor the write-ahead log beside it, which may
// hold writes the database file does not have yet.
func TestRestoreOfADamagedArchiveLeavesTheDatabaseAlone(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	if err := mkdirAll(h.layout.BackupsDir, dirMode); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(h.layout.BackupsDir, "damaged.tar.gz")
	f, err := os.OpenFile(archive, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	writer := tar.NewWriter(gz)
	// The database is whole; the binary after it breaks off.
	for _, member := range []struct {
		name, body string
		size       int64
	}{
		{"data/gpuworks.db", "snapshot database", 17},
		{"bin/gpuworks", "half a bin", 4096},
	} {
		if err := writer.WriteHeader(&tar.Header{Name: member.name, Mode: 0o600, Typeflag: tar.TypeReg, Size: member.size}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(writer, member.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(gz.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(h.layout.DataDir, "gpuworks.db")
	writeFile(t, db, "live database", 0o600)
	writeFile(t, db+"-wal", "live wal", 0o600)

	policy, err := h.installer.sensitiveFilePolicy()
	if err != nil {
		t.Fatal(err)
	}
	if err := h.installer.restoreFiles(archive, policy, backupInventory{sqlite: true, binary: true}, false); err == nil {
		t.Fatal("a damaged archive was restored")
	}
	if got := readFile(t, db); got != "live database" {
		t.Fatalf("database = %q", got)
	}
	if got := readFile(t, db+"-wal"); got != "live wal" {
		t.Fatalf("write-ahead log = %q", got)
	}
	for _, dir := range []string{h.layout.DataDir, filepath.Dir(h.layout.Binary())} {
		left, err := filepath.Glob(filepath.Join(dir, "*.restore*"))
		if err != nil || len(left) != 0 {
			t.Fatalf("temporary files left in %s: %v, %v", dir, left, err)
		}
	}
}

func TestCopyArchiveMemberLimits(t *testing.T) {
	const beyond = int64(maxExtractedBinaryBytes) + 1
	for _, name := range []string{binaryPath(), helperArchivePath()} {
		err := copyArchiveMember(io.Discard, strings.NewReader(""), &tar.Header{Name: name, Size: beyond})
		if err == nil || !strings.Contains(err.Error(), "beyond the") {
			t.Errorf("%s: err = %v, want the size refused", name, err)
		}
	}
	err := copyArchiveMember(io.Discard, strings.NewReader("short"), &tar.Header{Name: "data/gpuworks.db", Size: 100})
	if err == nil || !strings.Contains(err.Error(), "5 of 100 bytes") {
		t.Errorf("short copy: err = %v", err)
	}
	if err := copyArchiveMember(io.Discard, strings.NewReader("whole"), &tar.Header{Name: "data/gpuworks.db", Size: 5}); err != nil {
		t.Error(err)
	}
}
