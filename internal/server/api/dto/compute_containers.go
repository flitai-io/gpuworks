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
	// HardLimit makes a new volume one that cannot grow over its limit; nil is
	// the site's default. It cannot be changed later.
	HardLimit *bool `json:"hard_limit,omitempty"`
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
	Visibility string `json:"visibility,omitempty"` // public (default) | private | password
	// Password goes with the visibility password: 8 to 128 bytes, stored
	// hashed and never answered.
	Password string `json:"password,omitempty"`
}

// ComputeContainerCreateRequest creates a compute container and starts it. Wait
// queues it when no node has the cards now.
type ComputeContainerCreateRequest struct {
	Name     string `json:"name"`
	Image    string `json:"image"`
	Template string `json:"template,omitempty"`
	// Privileged makes the container root on its node, which it has to itself:
	// all cards, CPU and memory. gpu names the node or the kind of its cards and
	// no count, and there is no size. For platform administrators, on the nodes
	// the policy allows. It cannot be changed later.
	Privileged bool `json:"privileged,omitempty"`
	// RunProgram runs the image's own program. When false the container only
	// stays up, for its user to log in to; when absent the image decides
	// (ComputeContainerOfferImage.RunProgram). Entrypoint and Command name
	// another program, and imply it.
	RunProgram *bool                      `json:"run_program,omitempty"`
	Entrypoint []string                   `json:"entrypoint,omitempty"`
	Command    []string                   `json:"command,omitempty"`
	Env        map[string]string          `json:"env,omitempty"`
	GPU        ComputeContainerGPURequest `json:"gpu"`
	// Size is the CPU and memory asked for; what it leaves out or at 0 is the
	// site's own.
	Size    *ComputeContainerSize          `json:"size,omitempty"`
	Volume  *ComputeContainerVolumeRequest `json:"volume,omitempty"`
	Mounts  []ComputeContainerMountRequest `json:"mounts,omitempty"`
	Ports   []ComputeContainerPortRequest  `json:"ports,omitempty"`
	SSHUser string                         `json:"ssh_user,omitempty"`
	// SSHKeyIDs are those of the caller's keys that log in to it over SSH; none
	// by default.
	SSHKeyIDs []uint `json:"ssh_key_ids,omitempty"`
	// WebPassword is the login of the web interface of an official image
	// (ComputeContainerOfferImage), 8 to 128 bytes; it is stored hashed and never answered.
	WebPassword string `json:"web_password,omitempty"`
	Wait        bool   `json:"wait,omitempty"`
}

// ComputeContainerStartRequest starts a stopped compute container, with the
// cards it had asked for unless gpu says otherwise.
type ComputeContainerStartRequest struct {
	GPU  *ComputeContainerGPURequest `json:"gpu,omitempty"`
	Size *ComputeContainerSize       `json:"size,omitempty"`
	Wait bool                        `json:"wait,omitempty"`
}

// ComputeContainerMoveRequest makes a compute container like a stopped one on
// another node: the one gpu names, or one the server picks. Name is "" for the
// old one's with a number.
type ComputeContainerMoveRequest struct {
	Name string                      `json:"name,omitempty"`
	GPU  *ComputeContainerGPURequest `json:"gpu,omitempty"`
	Size *ComputeContainerSize       `json:"size,omitempty"`
}

// Steps of a move, in their order.
const (
	ComputeContainerMoveSaving     = "saving" // the system disk is made an image
	ComputeContainerMoveSystemDisk = "system_disk"
	ComputeContainerMoveVolume     = "volume"
)

// ComputeContainerMoveProgress is how far a move is; Step is empty while it
// waits for a node or for its turn.
type ComputeContainerMoveProgress struct {
	Step       string `json:"step"`
	BytesDone  int64  `json:"bytes_done"`
	BytesTotal *int64 `json:"bytes_total"` // about; null when unknown
}

// ComputeContainerPull is how much of its image a node has downloaded. The
// total grows while the runtime is still finding layers.
type ComputeContainerPull struct {
	BytesDone  int64  `json:"bytes_done"`
	BytesTotal *int64 `json:"bytes_total"` // about; null when unknown
}

// ComputeContainerMove is a move to the compute container it is shown with.
type ComputeContainerMove struct {
	From string `json:"from"` // the ID of the one it takes the files of
	ComputeContainerMoveProgress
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
	Shared             bool       `json:"shared"`   // usable from every node of the storage
	Together           bool       `json:"together"` // containers on several nodes can mount it at once
	NodeUUID           string     `json:"node_uuid"`
	Node               string     `json:"node"`
	LimitBytes         int64      `json:"limit_bytes"`
	UsedBytes          *int64     `json:"used_bytes"`
	MeasuredAt         *time.Time `json:"measured_at"`
	Enforced           bool       `json:"enforced"`        // it cannot grow over LimitBytes
	MinLimitBytes      int64      `json:"min_limit_bytes"` // the least LimitBytes can be changed to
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
	// Privileged: whoever logs in to it is root on its node.
	Privileged bool `json:"privileged"`

	GPU         ComputeContainerGPU `json:"gpu"`
	CPUMillis   int64               `json:"cpu_millis"`
	MemoryBytes int64               `json:"memory_bytes"`

	Volume   *ComputeContainerVolume   `json:"volume"`
	Mounts   []ComputeContainerMount   `json:"mounts"`
	Ports    []ComputeContainerPort    `json:"ports"`
	Snapshot *ComputeContainerSnapshot `json:"snapshot"`

	// Pull is how far the node is with the image, null while it does not pull.
	Pull *ComputeContainerPull `json:"pull"`

	// Move is there while the files of another one are copied to this one, or
	// that failed; MovingTo is the one that this one's files are copied to.
	Move     *ComputeContainerMove `json:"move"`
	MovingTo string                `json:"moving_to,omitempty"`

	// SSHKeys are the keys that log in to it over SSH, administrators' own
	// included.
	SSHKeys []ComputeContainerSSHKey `json:"ssh_keys"`

	Network ComputeContainerReach `json:"network"`
	// SSHGateway: the site lets users in over SSH. SSHCommand and SSHConfig are
	// how, empty until the container runs.
	SSHGateway bool   `json:"ssh_gateway"`
	SSHCommand string `json:"ssh_command"`
	SSHConfig  string `json:"ssh_config"`

	SystemDiskBytes *int64 `json:"system_disk_bytes"`
	Unisolated      bool   `json:"unisolated"`
	// ProgramExitCode is how the program of the running container ended; null
	// while it runs, or when it runs none. The container stays up after it.
	ProgramExitCode *int `json:"program_exit_code"`
	// LimitsHidden is which of the machine's numbers it reads in place of its
	// own while it runs: "cpu_memory", "cpu" or "".
	LimitsHidden string `json:"limits_hidden"`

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

// ComputeContainerSSHKey is a key that logs in to a compute container, and whose
// it is.
type ComputeContainerSSHKey struct {
	ID          uint   `json:"id"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	OwnerID     uint   `json:"owner_id"`
	Owner       string `json:"owner"`
}

// ComputeContainerReach is what a compute container reaches: as the site's
// policy says (mode site) or, instead of it, what its own mode, one of the
// policy's network_mode, and lists say.
type ComputeContainerReach struct {
	Mode          string   `json:"mode"`
	AllowNetworks []string `json:"allow_networks"`
	DenyNetworks  []string `json:"deny_networks"`
}

// ComputeContainerSSHKeysRequest names those of the caller's keys that log in
// to a compute container; it leaves other accounts' alone.
type ComputeContainerSSHKeysRequest struct {
	SSHKeyIDs []uint `json:"ssh_key_ids"`
}

// ComputeContainerImageProgramRequest asks what an image runs by itself.
type ComputeContainerImageProgramRequest struct {
	Image string `json:"image"`
}

// ComputeContainerImageProgram is that program as one line for a shell; empty
// when the image names none.
type ComputeContainerImageProgram struct {
	Command string `json:"command"`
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

// ComputeContainerSavedImage is an image saved from a compute container. Image
// is the reference a new compute container names to start from it, on a node
// that holds it unless it was pushed to a registry.
type ComputeContainerSavedImage struct {
	ID                 uint   `json:"id"`
	Name               string `json:"name"`
	Image              string `json:"image"`
	OwnerID            uint   `json:"owner_id"`
	Owner              string `json:"owner"`
	ComputeContainerID string `json:"compute_container_id"` // it was saved from; may be gone
	NodeUUID           string `json:"node_uuid"`            // empty when no node holds it any more
	Node               string `json:"node"`
	SizeBytes          int64  `json:"size_bytes"`
	InUse              bool   `json:"in_use"`   // a compute container was made from it
	Deleting           bool   `json:"deleting"` // its files are still to go
	// RegistryImage is where it was last pushed or is being pushed to, PushState
	// how that went (pushing, pushed, failed; empty for never). A pushed image
	// starts on every node.
	RegistryImage string    `json:"registry_image"`
	PushState     string    `json:"push_state"`
	PushMessage   string    `json:"push_message"` // why it failed, in the runtime's words
	Actions       []string  `json:"actions"`      // delete, push
	CreatedAt     time.Time `json:"created_at"`
}

// ComputeContainerKeepRequest puts the idle stop off.
type ComputeContainerKeepRequest struct {
	Hours int `json:"hours"`
}

// ComputeContainerPortVisibilityRequest changes who may open a port; the fields
// are those of ComputeContainerPortRequest.
type ComputeContainerPortVisibilityRequest struct {
	Visibility string `json:"visibility"`
	Password   string `json:"password,omitempty"`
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

// ComputeContainerOffers is what a caller can ask for now: the cards, and what
// the site lets every compute container do.
type ComputeContainerOffers struct {
	Items []ComputeContainerOffer `json:"items"`
	// UsableNodes is how many nodes could take a compute container now, with
	// cards or without.
	UsableNodes int `json:"usable_nodes"`
	// Privileged is what a privileged one can ask for; null for whoever may not
	// create one.
	Privileged *ComputeContainerPrivilegedOffers `json:"privileged"`
	// CPUOnly is the size of a compute container without cards.
	CPUOnly ComputeContainerSize `json:"cpu_only"`
	// MaxCPUOnly is the most a request without cards may ask for.
	MaxCPUOnly ComputeContainerSize `json:"max_cpu_only"`
	// PublicPorts allows ports that open without a console login: HTTP ports
	// that are public or have a password, and every TCP port of the entry.
	PublicPorts bool `json:"public_ports"`
	// MaxKeepHours is the longest an idle stop can be put off at a time.
	MaxKeepHours int `json:"max_keep_hours"`
	// VolumeLimitBytes and VolumeHardLimit are what a new data volume gets
	// unless the request says otherwise.
	VolumeLimitBytes int64 `json:"volume_limit_bytes"`
	VolumeHardLimit  bool  `json:"volume_hard_limit"`
	// Images are the ones GPUWorks builds for compute containers.
	Images []ComputeContainerOfferImage `json:"images"`
}

// ComputeContainerPrivilegedOffers are the nodes a privileged compute container
// can have, each whole.
type ComputeContainerPrivilegedOffers struct {
	// HostAccess: the platform's security settings let containers reach the
	// host. Without it nothing is offered.
	HostAccess  bool                    `json:"host_access"`
	Items       []ComputeContainerOffer `json:"items"`
	UsableNodes int                     `json:"usable_nodes"`
}

// ComputeContainerOfferImage is an image GPUWorks builds for compute
// containers; the client words the id.
type ComputeContainerOfferImage struct {
	ID    string `json:"id"`
	Image string `json:"image"`
	// WebPort is the port of its web interface, which starts only when the
	// request has a web_password; 0 is an image without one.
	WebPort int `json:"web_port,omitempty"`
	// RunProgram is what a create request without run_program gets.
	RunProgram bool `json:"run_program,omitempty"`
	// Vendor is the only one whose cards its software uses, empty for any.
	Vendor string `json:"vendor,omitempty"`
}

// ComputeContainerSize is the CPU and memory of a compute container.
type ComputeContainerSize struct {
	CPUMillis   int64 `json:"cpu_millis"`
	MemoryBytes int64 `json:"memory_bytes"`
}

// ComputeContainerOffer is a kind of card the caller can ask for.
type ComputeContainerOffer struct {
	Vendor string `json:"vendor"`
	Model  string `json:"model"`
	// MemoryBytes is one card's memory.
	MemoryBytes int64 `json:"memory_bytes"`
	// PerGPU is the CPU and memory each card brings along, MaxPerGPU the most
	// a request may ask for by card.
	PerGPU    ComputeContainerSize `json:"per_gpu"`
	MaxPerGPU ComputeContainerSize `json:"max_per_gpu"`
	Total     int                  `json:"total"`
	Free      int                  `json:"free"`
	// MaxOnOneNode is the most a request can count; MaxFreeOnOneNode the
	// most it can count without waiting.
	MaxOnOneNode     int                         `json:"max_on_one_node"`
	MaxFreeOnOneNode int                         `json:"max_free_on_one_node"`
	Waiting          int                         `json:"waiting"`
	Nodes            []ComputeContainerOfferNode `json:"nodes"`
}

// ComputeContainerOfferNode is one node of an offer, for choosing cards by hand.
type ComputeContainerOfferNode struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
	// GPUsByMemory is how many cards the node's memory lasts for at PerGPU:
	// fewer than it has when the site gives a card more than its share.
	GPUsByMemory int                         `json:"gpus_by_memory"`
	GPUs         []ComputeContainerOfferCard `json:"gpus"`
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
