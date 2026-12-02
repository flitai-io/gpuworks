package sdk_test

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The files vendored from the platform (CONTRACTS lists them with their
// sha256) must be the files the extraction copied: a hand edit, or a refresh
// that did not rewrite CONTRACTS, fails here. `make check-contracts` holds the
// same list to the platform source at the commit platform.pin names.
func TestVendoredFilesMatchContracts(t *testing.T) {
	f, err := os.Open("CONTRACTS")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	listed := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "platform-") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 3 {
			t.Fatalf("CONTRACTS line %q: want <sha256> <path> <platform path>", line)
		}
		listed[fields[1]] = fields[0]
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(listed) == 0 {
		t.Fatal("CONTRACTS lists no files")
	}
	for path, want := range listed {
		raw, err := os.ReadFile(filepath.FromSlash(path))
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		sum := sha256.Sum256(raw)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("%s: sha256 %s, CONTRACTS says %s: the file is vendored from the platform and must not be edited here", path, got, want)
		}
	}

	// A vendored reader file CONTRACTS does not list is a file somebody added.
	files, err := filepath.Glob("appspec/*.go")
	if err != nil {
		t.Fatal(err)
	}
	var unlisted []string
	for _, p := range files {
		if _, ok := listed[filepath.ToSlash(p)]; !ok && !strings.HasSuffix(p, "_test.go") {
			unlisted = append(unlisted, p)
		}
	}
	sort.Strings(unlisted)
	if len(unlisted) > 0 {
		t.Errorf("appspec files that CONTRACTS does not list: %v", unlisted)
	}
}
