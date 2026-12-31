package proto

// RPCComputeContainerImageProgram asks what an image runs by itself. The node
// need not have the image: it then asks a registry, and downloads no layer.
const RPCComputeContainerImageProgram = "compute_container.image.program"

// ComputeContainerImageProgramParams names the image and where to look for it.
type ComputeContainerImageProgramParams struct {
	Image               string               `json:"image"`
	ImagePullCandidates []ImagePullCandidate `json:"image_pull_candidates,omitempty"`
}

// ComputeContainerImageProgramResult is what the image's configuration says;
// both are empty of an image that names no program.
type ComputeContainerImageProgramResult struct {
	Entrypoint []string `json:"entrypoint,omitempty"`
	Cmd        []string `json:"cmd,omitempty"`
}
