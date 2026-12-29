package api

import (
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/pkg/model/modelmetadata"
)

// lacksMetadata reports a model whose source was never read: registered
// offline, or while the management node could not reach it.
func lacksMetadata(m *store.Model) bool {
	return m.Meta == "" || m.WeightBytes == 0
}

// modelPathCompletion builds the revision pin and missing metadata derived
// from an inspected local directory so RegisterModelPathAudited can apply them
// atomically in the same transaction as the file registration.
func modelPathCompletion(m *store.Model, in modelmetadata.DirInspection) store.ModelPathCompletion {
	var complete store.ModelPathCompletion
	if m.Source == "huggingface" && in.Revision != "" {
		complete.PinRevision = in.Revision
	}
	if lacksMetadata(m) {
		complete.FillFrom = modelDirFromReport(in.Report).model(m.Source, m.SourceID, m.Revision, m.Name, in.SizeBytes)
	}
	return complete
}
