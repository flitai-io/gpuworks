package dto

import "time"

// ComputeContainerGPURequest asks for cards: count of a model, wherever they are
// free; node_uuid narrows it to a node and gpu_indexes to cards of that node.
type ComputeContainerGPURequest struct {
	Vendor     string `json:"vendor,omitempty"`
	Model      string `json:"model,omitempty"`
	Count      int    `json:"count"`
	NodeUUID   string `json:"node_uuid,omitempty"`
	GPUIndexes []int  `json:"gpu_indexes,omitempty"`
}

// ComputeContainerVolumeRequest names an existing data volume (id) or a new one.
type ComputeContainerVolumeRequest struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	StorageID  uint   `json:"storage_id,omitempty"`
	LimitBytes *int64 `json:"limit_bytes,omitempty"`
}

// ComputeContainerMountRequest mounts a platform model or a shared directory
// read-only at its usual place, /models/<name> or /shared/<name>.
type ComputeContainerMountRequest struct {
	Kind string `json:"kind"` // model | shared
	ID   uint   `json:"id"`
}

// ComputeContainerMount is a mounted model or shared directory and its place.
type ComputeContainerMount struct {
	Kind   string `json:"kind"`
	ID     uint   `json:"id"`
	Target string `json:"target"`
}

// ComputeContainerPortRequest declares a port the container listens on.
type ComputeContainerPortRequest struct {
	Port       int    `json:"port"`
	Name       string `json:"name,omitempty"`
	Protocol   string `json:"protocol,omitempty"`   // http (default) | tcp
	Visibility string `json:"visibility,omitempty"` // public (default) | private
}

// ComputeContainerCreateRequest creates a compute container and starts it. Wait
// queues it when no node has the cards now.
type ComputeContainerCreateRequest struct {
	Name       string                         `json:"name"`
	Image      string                         `json:"image"`
	Template   string                         `json:"template,omitempty"`
	Entrypoint []string                       `json:"entrypoint,omitempty"`
	Command    []string                       `json:"command,omitempty"`
	Env        map[string]string              `json:"env,omitempty"`
	GPU        ComputeContainerGPURequest     `json:"gpu"`
	Volume     *ComputeContainerVolumeRequest `json:"volume,omitempty"`
	Mounts     []ComputeContainerMountRequest `json:"mounts,omitempty"`
	Ports      []ComputeContainerPortRequest  `json:"ports,omitempty"`
	SSHUser    string                         `json:"ssh_user,omitempty"`
	// WebPassword is the login of the template's web interface, 8 to 128
	// bytes; it is stored hashed and never answered.
	WebPassword string `json:"web_password,omitempty"`
	Wait        bool   `json:"wait,omitempty"`
}

// ComputeContainerStartRequest starts a stopped compute container, with the
// cards it had asked for unless gpu says otherwise.
type ComputeContainerStartRequest struct {
	GPU  *ComputeContainerGPURequest `json:"gpu,omitempty"`
	Wait bool                        `json:"wait,omitempty"`
}

// ComputeContainerGPU is what a compute container asked for and the cards it holds.
type ComputeContainerGPU struct {
	Vendor  string `json:"vendor"`
	Model   string `json:"model"`
	Count   int    `json:"count"`
	Indexes []int  `json:"indexes"` // held now; empty when it is stopped
}

// ComputeContainerPort is a declared port and how to reach it.
type ComputeContainerPort struct {
	Port       int    `json:"port"`
	Name       string `json:"name"`
	Protocol   string `json:"protocol"`
	Visibility string `json:"visibility"`
	// URL (http) or Address (tcp) is empty while the site has no entry for
	// it; Unavailable then says why, as a code.
	URL         string `json:"url"`
	Address     string `json:"address"`
	Unavailable string `json:"unavailable,omitempty"`
}

// ComputeContainerPortOpen is how a browser opens an HTTP port. With a Ticket
// it posts that, once and within a minute, as the form field "ticket" to URL;
// without one it goes to URL.
type ComputeContainerPortOpen struct {
	URL    string `json:"url"`
	Ticket string `json:"ticket,omitempty"`
}

// ComputeContainerVolume is a data volume.
type ComputeContainerVolume struct {
	ID                 string     `json:"id"`
	Name               string     `json:"name"`
	OwnerID            uint       `json:"owner_id"`
	Owner              string     `json:"owner"`
	StorageID          uint       `json:"storage_id"`
	Storage            string     `json:"storage"`
	Shared             bool       `json:"shared"` // usable from every node of the storage
	NodeUUID           string     `json:"node_uuid"`
	Node               string     `json:"node"`
	LimitBytes         int64      `json:"limit_bytes"`
	UsedBytes          *int64     `json:"used_bytes"`
	MeasuredAt         *time.Time `json:"measured_at"`
	Enforced           bool       `json:"enforced"`
	ComputeContainerID string     `json:"compute_container_id"`
	// State is active, trashing or trashed (in the trash until PurgeAt),
	// restoring or deleting; Actions is what the caller can do with it now:
	// resize, delete, restore, purge (delete for good).
	State     string     `json:"state"`
	PurgeAt   *time.Time `json:"purge_at"`
	Actions   []string   `json:"actions"`
	CreatedAt time.Time  `json:"created_at"`
}

// ComputeContainerSnapshot is the last save as image.
type ComputeContainerSnapshot struct {
	Name      string `json:"name"`
	State     string `json:"state"`
	Code      string `json:"code,omitempty"`
	Message   string `json:"message,omitempty"`
	SizeBytes int64  `json:"size_bytes"`
}

// ComputeContainer is a compute container. Actions are what the caller may do now.
type ComputeContainer struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	OwnerID  uint   `json:"owner_id"`
	Owner    string `json:"owner"`
	State    string `json:"state"`
	Code     string `json:"code,omitempty"`
	Message  string `json:"message,omitempty"`
	NodeUUID string `json:"node_uuid"`
	Node     string `json:"node"`
	Image    string `json:"image"`
	Template string `json:"template"`

	GPU         ComputeContainerGPU `json:"gpu"`
	CPUMillis   int64               `json:"cpu_millis"`
	MemoryBytes int64               `json:"memory_bytes"`

	Volume   *ComputeContainerVolume   `json:"volume"`
	Mounts   []ComputeContainerMount   `json:"mounts"`
	Ports    []ComputeContainerPort    `json:"ports"`
	Snapshot *ComputeContainerSnapshot `json:"snapshot"`

	// SSHCommand and SSHConfig are empty while the site has no SSH gateway.
	SSHCommand string `json:"ssh_command"`
	SSHConfig  string `json:"ssh_config"`

	SystemDiskBytes *int64 `json:"system_disk_bytes"`
	Unisolated      bool   `json:"unisolated"`

	QueueAhead   *int       `json:"queue_ahead"` // while it waits for cards
	WaitDeadline *time.Time `json:"wait_deadline"`
	IdleSince    *time.Time `json:"idle_since"`
	IdleStopAt   *time.Time `json:"idle_stop_at"`
	// IdleStopSoon: the idle stop is near enough that its owner is warned.
	IdleStopSoon bool `json:"idle_stop_soon"`

	Actions   []string   `json:"actions"`
	CreatedAt time.Time  `json:"created_at"`
	StartedAt *time.Time `json:"started_at"`
	StoppedAt *time.Time `json:"stopped_at"`
}

// ComputeContainerPage is a page of compute containers.
type ComputeContainerPage struct {
	Items    []ComputeContainer `json:"items"`
	Page     int                `json:"page"`
	PageSize int                `json:"page_size"`
	Total    int64              `json:"total"`
}

// ComputeContainerImageRequest saves a compute container as an image.
type ComputeContainerImageRequest struct {
	Name string `json:"name"`
}

// ComputeContainerKeepRequest puts the idle stop off.
type ComputeContainerKeepRequest struct {
	Hours int `json:"hours"`
}

// ComputeContainerPortVisibilityRequest opens a port to everyone or its owner only.
type ComputeContainerPortVisibilityRequest struct {
	Visibility string `json:"visibility"` // public | private
}

// ComputeContainerVolumeRestoreRequest takes a data volume out of the trash, under
// Name when it is given.
type ComputeContainerVolumeRestoreRequest struct {
	Name string `json:"name,omitempty"`
}

// ComputeContainerVolumeResizeRequest changes a data volume's limit; 0 is none.
type ComputeContainerVolumeResizeRequest struct {
	LimitBytes int64 `json:"limit_bytes"`
}

// Kinds of ComputeContainerStartOption.
const (
	ComputeContainerStartWait       = "wait"
	ComputeContainerStartFewer      = "fewer"
	ComputeContainerStartOtherModel = "other_model"
	ComputeContainerStartCPUOnly    = "cpu_only"
)

// ComputeContainerStartOption is a way to start a compute container whose cards
// are taken.
type ComputeContainerStartOption struct {
	Kind  string `json:"kind"`
	Model string `json:"model,omitempty"` // fewer, other_model
	Count int    `json:"count,omitempty"` // fewer, other_model
	Ahead int    `json:"ahead,omitempty"` // wait
}

// ComputeContainerOffer is a kind of card the caller can ask for.
type ComputeContainerOffer struct {
	Vendor string `json:"vendor"`
	Model  string `json:"model"`
	// MemoryBytes is one card's memory.
	MemoryBytes int64 `json:"memory_bytes"`
	Total       int   `json:"total"`
	Free        int   `json:"free"`
	// MaxOnOneNode is the most a request can count; MaxFreeOnOneNode the
	// most it can count without waiting.
	MaxOnOneNode     int                         `json:"max_on_one_node"`
	MaxFreeOnOneNode int                         `json:"max_free_on_one_node"`
	Waiting          int                         `json:"waiting"`
	Nodes            []ComputeContainerOfferNode `json:"nodes"`
}

// ComputeContainerOfferNode is one node of an offer, for choosing cards by hand.
type ComputeContainerOfferNode struct {
	UUID        string                      `json:"uuid"`
	Name        string                      `json:"name"`
	CPUMillis   int64                       `json:"cpu_millis_per_gpu"`
	MemoryBytes int64                       `json:"memory_bytes_per_gpu"`
	GPUs        []ComputeContainerOfferCard `json:"gpus"`
}

// ComputeContainerOfferCard is one card of an offered node.
type ComputeContainerOfferCard struct {
	Index int  `json:"index"`
	Free  bool `json:"free"`
}

// ComputeContainerSharedDirRequest offers a directory of a storage to all users.
type ComputeContainerSharedDirRequest struct {
	Name      string `json:"name"` // mounted at /shared/<name>
	StorageID uint   `json:"storage_id"`
	Path      string `json:"path"` // relative to the storage's root
	ReadOnly  bool   `json:"read_only"`
}

// ComputeContainerSharedDir is a directory users can mount.
type ComputeContainerSharedDir struct {
	ID        uint   `json:"id"`
	Name      string `json:"name"`
	StorageID uint   `json:"storage_id"`
	Storage   string `json:"storage"`
	Path      string `json:"path"`
	ReadOnly  bool   `json:"read_only"`
}

// ComputeContainerQuotaRequest is an account's own quota; 0 is no limit.
type ComputeContainerQuotaRequest struct {
	MaxGPUs              int `json:"max_gpus"`
	MaxComputeContainers int `json:"max_compute_containers"`
}

// ComputeContainerQuota is what an account may use and uses. Own: it has a quota of
// its own rather than the site's.
type ComputeContainerQuota struct {
	MaxGPUs              int  `json:"max_gpus"`
	MaxComputeContainers int  `json:"max_compute_containers"`
	Own                  bool `json:"own"`
	GPUs                 int  `json:"gpus"`
	ComputeContainers    int  `json:"compute_containers"`
}

// SSHKeyRequest registers a public key, a line of a .pub file.
type SSHKeyRequest struct {
	Name      string `json:"name,omitempty"` // the line's comment when empty
	PublicKey string `json:"public_key"`
}

// SSHKey is a key an account registered.
type SSHKey struct {
	ID          uint      `json:"id"`
	Name        string    `json:"name"`
	PublicKey   string    `json:"public_key"`
	Fingerprint string    `json:"fingerprint"`
	CreatedAt   time.Time `json:"created_at"`
}
