package dirsize

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBytesCountsEachInodeOnceAndFollowsNoLink(t *testing.T) {
	outside, dir := t.TempDir(), t.TempDir()
	write := func(path string, n int) {
		if err := os.WriteFile(path, make([]byte, n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(outside, "big"), 1<<22)
	write(filepath.Join(dir, "a"), 1<<20)
	before, err := Bytes(t.Context(), dir)
	if err != nil || before < 1<<20 || before >= 1<<22 {
		t.Fatalf("size = %d, %v", before, err)
	}
	if err := os.Link(filepath.Join(dir, "a"), filepath.Join(dir, "hard")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	after, err := Bytes(t.Context(), dir)
	if err != nil || after >= before+1<<20 {
		t.Fatalf("with a hard link and a symlink: %d (was %d), %v", after, before, err)
	}
}

func TestBytesFailsOnAMissingRootAndWhenCancelled(t *testing.T) {
	if _, err := Bytes(t.Context(), filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("a missing directory has a size")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Bytes(ctx, t.TempDir()); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled = %v", err)
	}
}
