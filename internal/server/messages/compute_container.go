package messages

// Codes of compute container (compute container) and SSH key requests. What a node
// reports of a container has its codes in proto (ErrorComputeContainer*).
const (
	// ErrorComputeContainerRequestInvalid: params field and reason (a
	// compute container.Reason* word).
	ErrorComputeContainerRequestInvalid = "COMPUTE_CONTAINER_REQUEST_INVALID"
	// ErrorComputeContainerNotFound: no such compute container, volume, key or shared
	// directory for the caller (params kind).
	ErrorComputeContainerNotFound = "COMPUTE_CONTAINER_NOT_FOUND"
	// ErrorComputeContainerNameTaken: the owner has one of that name (params name).
	ErrorComputeContainerNameTaken = "COMPUTE_CONTAINER_NAME_TAKEN"
	// ErrorComputeContainerState: its state does not allow the action (params state).
	ErrorComputeContainerState = "COMPUTE_CONTAINER_STATE_CONFLICT"
	// ErrorComputeContainerQuota: params kind (gpus, compute_containers, volumes,
	// saved_images), used,
	// want, limit.
	ErrorComputeContainerQuota = "COMPUTE_CONTAINER_QUOTA_EXCEEDED"
	// ErrorComputeContainerNoCards: no node has the cards now (params count, model,
	// ahead). The answer carries start_options.
	ErrorComputeContainerNoCards = "COMPUTE_CONTAINER_NO_FREE_CARDS"
	// ErrorComputeContainerNoMemory: as ErrorComputeContainerNoCards, where a node has
	// the cards but not the memory now.
	ErrorComputeContainerNoMemory = "COMPUTE_CONTAINER_NO_FREE_MEMORY"
	// ErrorComputeContainerNoNode: no node can ever take it as asked (params
	// reason: a compute container.Node* word, the commonest one).
	ErrorComputeContainerNoNode = "COMPUTE_CONTAINER_NO_NODE"
	// ErrorComputeContainerQueueFull: too many starts wait for cards already.
	ErrorComputeContainerQueueFull = "COMPUTE_CONTAINER_QUEUE_FULL"
	// ErrorComputeContainerVolumeInUse: another compute container mounts it
	// (params name).
	ErrorComputeContainerVolumeInUse = "COMPUTE_CONTAINER_VOLUME_IN_USE"
	// ErrorComputeContainerStorageFull: the storage (params storage) is down to
	// the free space the site keeps in reserve, so no data volume is added to it
	// or grown on it.
	ErrorComputeContainerStorageFull = "COMPUTE_CONTAINER_STORAGE_FULL"
	// ErrorComputeContainerPublicPortsOff: the site allows no public ports.
	ErrorComputeContainerPublicPortsOff = "COMPUTE_CONTAINER_PUBLIC_PORTS_OFF"
	// ErrorComputeContainerPrivilegedOff: the platform's security settings keep
	// containers from the host, so no privileged one starts.
	ErrorComputeContainerPrivilegedOff = "COMPUTE_CONTAINER_PRIVILEGED_OFF"
	// ErrorComputeContainerPrivilegedAdminOnly: only platform administrators
	// create privileged ones.
	ErrorComputeContainerPrivilegedAdminOnly = "COMPUTE_CONTAINER_PRIVILEGED_ADMIN_ONLY"
	// ErrorComputeContainerEntryOff: the site offers no way to reach a container's
	// ports from outside.
	ErrorComputeContainerEntryOff = "COMPUTE_CONTAINER_ENTRY_OFF"
	// ErrorComputeContainerEntryWaiting: the port waits for a free one of the
	// site's entry pool.
	ErrorComputeContainerEntryWaiting = "COMPUTE_CONTAINER_ENTRY_WAITING"
	// ErrorComputeContainerSharedDirInUse: compute containers mount the shared
	// directory.
	ErrorComputeContainerSharedDirInUse = "COMPUTE_CONTAINER_SHARED_DIR_IN_USE"
	// ErrorNodeDeleteHasComputeContainers: the node has compute containers or local
	// data volumes.
	ErrorNodeDeleteHasComputeContainers = "NODE_DELETE_HAS_COMPUTE_CONTAINERS"
	// ErrorComputeContainerPolicyInvalid: the site's policy holds a value out of its
	// bounds (params detail).
	ErrorComputeContainerPolicyInvalid = "COMPUTE_CONTAINER_POLICY_INVALID"
	// ErrorComputeContainerImageRepositoryOff: the site names no registry to
	// push saved images to.
	ErrorComputeContainerImageRepositoryOff = "COMPUTE_CONTAINER_IMAGE_REPOSITORY_OFF"
	// ErrorComputeContainerImagePushState: the saved image is being pushed or
	// deleted, was pushed already, or is on no node.
	ErrorComputeContainerImagePushState = "COMPUTE_CONTAINER_IMAGE_PUSH_CONFLICT"
	// ErrorComputeContainerImageUnread: no node could read what the image runs
	// by itself (params detail). It can still be used.
	ErrorComputeContainerImageUnread = "COMPUTE_CONTAINER_IMAGE_UNREAD"
	// ErrorSSHKeyInvalid: params reason (format, options, weak, type).
	ErrorSSHKeyInvalid = "SSH_KEY_INVALID"
	// ErrorSSHKeyTaken: the account has this key already.
	ErrorSSHKeyTaken = "SSH_KEY_TAKEN"
)
