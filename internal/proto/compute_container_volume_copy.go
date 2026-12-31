package proto

// The files of a data volume go from one node to another in an authenticated
// connection between the two (modelsync's transport), or through the server
// where they do not reach each other. The server has the target receive, then
// the source send, and waits until the target has let go of the volume. A copy
// that did not end well is started anew, into a volume erased before.
const (
	RPCComputeContainerVolumeReceive = "compute_container.volume.receive"
	RPCComputeContainerVolumeSend    = "compute_container.volume.send"
	// RPCComputeContainerVolumeCopy asks the target how it goes.
	RPCComputeContainerVolumeCopy = "compute_container.volume.copy"
)

// PeerRelayVolume is the kind of a relayed copy of a data volume.
const PeerRelayVolume = "compute_container_volume"

// ComputeContainerVolumeReceiveParams has the target make the volume and wait
// for its files.
type ComputeContainerVolumeReceiveParams struct {
	TransferID string                `json:"transfer_id"`
	Volume     ComputeContainerMount `json:"volume"`
	Token      string                `json:"token"`
	// BindIP is the target's address on the network chosen for the copy,
	// empty for any.
	BindIP string `json:"bind_ip,omitempty"`
}

// ComputeContainerVolumeReceiveResult is where the source reaches the target.
type ComputeContainerVolumeReceiveResult struct {
	Endpoints   []string `json:"endpoints"`
	Fingerprint string   `json:"fingerprint"` // of the target's certificate
}

// ComputeContainerVolumeSendParams has the source send the volume's files. The
// answer comes when the target has them.
type ComputeContainerVolumeSendParams struct {
	TransferID  string                `json:"transfer_id"`
	Volume      ComputeContainerMount `json:"volume"`
	Token       string                `json:"token"`
	Endpoints   []string              `json:"endpoints"`
	Fingerprint string                `json:"fingerprint"`
	SourceIP    string                `json:"source_ip,omitempty"`
	// AllowRelay: a target out of reach is an answer (DirectDialError).
	AllowRelay bool `json:"allow_relay,omitempty"`
}

// ComputeContainerVolumeSendResult is what was sent.
type ComputeContainerVolumeSendResult struct {
	Entries         int64  `json:"entries"`
	Bytes           int64  `json:"bytes"` // of the files
	DirectDialError string `json:"direct_dial_error,omitempty"`
}

// ComputeContainerVolumeCopyParams names a copy the node receives.
type ComputeContainerVolumeCopyParams struct {
	TransferID string `json:"transfer_id"`
}

// States of a copy on its target.
const (
	// ComputeContainerVolumeCopyUnknown: the agent started since.
	ComputeContainerVolumeCopyUnknown = "unknown"
	ComputeContainerVolumeCopyRunning = "running"
	ComputeContainerVolumeCopyDone    = "done"
	ComputeContainerVolumeCopyFailed  = "failed"
)

// ComputeContainerVolumeCopyStatus is a copy on its target. While it runs,
// Bytes are those that arrived; then Entries and Bytes are as the source's.
type ComputeContainerVolumeCopyStatus struct {
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
	Entries int64  `json:"entries,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`
}
