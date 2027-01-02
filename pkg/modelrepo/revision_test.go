package modelrepo

import (
	"strings"
	"testing"
)

func TestIsCommitRevision(t *testing.T) {
	for revision, want := range map[string]bool{
		"48d788eca847d4d7548f375ad03d3c9312f6139e": true,
		"48D788E":   true,
		" a1b2c3d ": true,
		"a1b2c3":    false,
		"main":      false,
		"v1.0.0":    false,
		"":          false,
		"master":    false,
	} {
		if got := IsCommitRevision(revision); got != want {
			t.Errorf("IsCommitRevision(%q) = %v, want %v", revision, got, want)
		}
	}
}

func TestSameRevisionFoldsOnlyFullCommits(t *testing.T) {
	const commit = "48d788eca847d4d7548f375ad03d3c9312f6139e"
	upper := strings.ToUpper(commit)
	if got, ok := FullCommit(" " + upper + " "); !ok || got != commit {
		t.Fatalf("FullCommit(%q) = %q, %v", upper, got, ok)
	}
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{commit, upper, true},
		{"main", "main", true},
		{"main", "Main", false},
		{"48d788e", "48D788E", false},
		{commit, "48d788e", false},
		{commit, "main", false},
	} {
		if got := SameRevision(tc.a, tc.b); got != tc.want {
			t.Errorf("SameRevision(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
