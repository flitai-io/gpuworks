package deployment

import (
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// restoreTemplateSelection supplies the stored template layer to an edit.
// The deployment's runtime image comes from the draft or deployment row;
// Spec.Image identifies the image the template itself was validated on.
func restoreTemplateSelection(snapshot deploy.CatalogSelection) templateSelection {
	selection := templateSelection{
		Weight: weightSource{
			Provider: snapshot.WeightProvider, RepoID: snapshot.WeightRepoID,
			Revision: snapshot.WeightRevision, Subfolder: snapshot.WeightSubfolder,
		},
		ExtraArgs: snapshot.ExtraArgs, Env: snapshot.Env, Entrypoint: snapshot.Entrypoint,
		PreStartArgv: snapshot.PreStartArgv, PreStartScript: snapshot.PreStartScript, Assets: snapshot.RuntimeAssets,
		DockerArgs: snapshot.DockerArgs, Dirs: snapshot.Dirs, ImageSources: snapshot.ImageSources,
		Placement: snapshot.Placement, APIContract: snapshot.APIContract,
		Components: snapshot.Components, RankWeights: snapshot.RankWeights,
		Diff: snapshot.DeviatedFields, Deviated: len(snapshot.DeviatedFields) > 0, MatchedBy: snapshot.MatchedBy,
	}
	if snapshot.TemplateID != 0 {
		selection.Match = "spec-name"
		selection.Model = &store.InferenceModel{
			ID: snapshot.TemplateID, ModelID: snapshot.ModelID, Unsupported: string(snapshot.Unsupported),
		}
		selection.Spec = &store.InferenceSpecRow{
			CatalogChannel: snapshot.CatalogChannel, CatalogVersion: snapshot.CatalogVersion,
			Source: snapshot.SpecSource, Name: snapshot.SpecName, Scenario: snapshot.Scenario,
			Engine: snapshot.Engine, Image: snapshot.ValidatedImage(), Quantization: snapshot.Quantization,
			GPUs: string(snapshot.GPUs), PDMode: snapshot.PDMode,
			WeightBytes: snapshot.WeightBytes, RuntimeWeightBytes: snapshot.RuntimeWeightBytes,
			ShmBytes: snapshot.ShmBytes, MemlockUnlimited: snapshot.MemlockUnlimited, StartTimeoutSec: snapshot.StartTimeoutSec,
			CPULimitMillis: snapshot.CPULimitMillis, MemoryLimitBytes: snapshot.MemoryLimitBytes,
		}
	}
	return selection
}

func (s templateSelection) resourceLayer() deploy.ResourceLayer {
	if s.Spec == nil {
		return deploy.ResourceLayer{}
	}
	return deploy.ResourceLayer{CPUMillis: s.Spec.CPULimitMillis, MemoryBytes: s.Spec.MemoryLimitBytes}
}
