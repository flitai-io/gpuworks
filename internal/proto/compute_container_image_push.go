package proto

// RPCComputeContainerImagePush has a node push one of its saved images to a
// registry, with the login the node has for it. The first request starts the
// push and every further one with the same Target asks how it goes; an outcome
// is told once, so a request after it starts another push.
const RPCComputeContainerImagePush = "compute_container.image.push"

// ComputeContainerImagePushParams name the saved image and where it goes.
type ComputeContainerImagePushParams struct {
	Ref    string `json:"ref"`    // ComputeContainerSnapshotRef
	Target string `json:"target"` // a reference in the registry, with a tag
}

// ComputeContainerImagePushStatus says how a push goes.
type ComputeContainerImagePushStatus struct {
	State   string `json:"state"`             // ComputeContainerImagePush*
	Message string `json:"message,omitempty"` // why it failed, in the runtime's words
}

// How a push goes.
const (
	ComputeContainerImagePushRunning = "running"
	ComputeContainerImagePushDone    = "done"
	ComputeContainerImagePushFailed  = "failed"
)
