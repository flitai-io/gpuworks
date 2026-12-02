package docker

// NamedVolumes: docker creates a named volume on first use and keeps it.
func (d *Driver) NamedVolumes() bool { return true }

// PrivilegedContainers: docker runs a privileged container (--privileged).
func (d *Driver) PrivilegedContainers() bool { return true }
