package deployment

import (
	"strings"

	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/pkg/modelrepo"
)

// When a registered model is at another revision than a template source
// names. Spelling (full hashes, a provider's default branch) is settled
// before comparing; the two rules differ only in what a registered local
// directory's revision can prove.

// SourceRevision is the revision to ask source for. ModelScope uses master as
// its default branch; accepting Hugging Face's main silently produces an
// empty file listing and a zero-byte download.
func SourceRevision(source, revision string) string {
	if source == "modelscope" && strings.EqualFold(revision, "main") {
		return "master"
	}
	return revision
}

// revisionConflicts reports whether model is at a known revision other than
// the one source names. An unknown revision on either side (a copy scanned
// from a storage, a source that names none) conflicts with nothing, as in
// ADR 0018.
func revisionConflicts(source weightSource, model *store.Model) bool {
	want := SourceRevision(source.Provider, strings.TrimSpace(source.Revision))
	have := SourceRevision(model.Source, strings.TrimSpace(model.Revision))
	return want != "" && have != "" && !modelrepo.SameRevision(want, have)
}

// localRevisionConflict compares two revisions of a complete local directory,
// declared or observed. A local copy can record the commit an upstream branch
// resolved to: without asking the provider nothing says that the branch
// conflicts with that commit. Two commits, or two names, that differ do.
func localRevisionConflict(provider, a, b string) bool {
	if a == "" || b == "" || a == "local" || b == "local" {
		return false
	}
	return modelrepo.IsCommitRevision(a) == modelrepo.IsCommitRevision(b) &&
		!modelrepo.SameRevision(SourceRevision(provider, a), SourceRevision(provider, b))
}

// requestedRevisionConflicts applies the rule of the model's own kind, to say
// why a model the request names is refused.
func requestedRevisionConflicts(source weightSource, model *store.Model) bool {
	if strings.EqualFold(model.Source, "local") {
		return localRevisionConflict(source.Provider, source.Revision, model.Revision)
	}
	return revisionConflicts(source, model)
}
