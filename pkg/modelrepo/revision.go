package modelrepo

import "strings"

// IsCommitRevision reports whether a revision names a commit (hex, at least
// seven digits) rather than a branch or tag: the only kind of revision that
// pins a repository's content.
func IsCommitRevision(revision string) bool {
	revision = strings.TrimSpace(revision)
	if len(revision) < 7 {
		return false
	}
	for _, r := range strings.ToLower(revision) {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// FullCommit returns revision as a complete commit hash in lower case, and
// false for a branch, a tag or an abbreviated hash. Two spellings of a full
// hash name the same content; nothing else can be compared without the site.
func FullCommit(revision string) (string, bool) {
	revision = strings.TrimSpace(revision)
	if len(revision) != 40 || !IsCommitRevision(revision) {
		return "", false
	}
	return strings.ToLower(revision), true
}

// SameRevision reports whether two revisions are the same name or the same
// full commit. Branch and tag names are case-sensitive.
func SameRevision(a, b string) bool {
	if a == b {
		return true
	}
	left, ok := FullCommit(a)
	if !ok {
		return false
	}
	right, ok := FullCommit(b)
	return ok && left == right
}
