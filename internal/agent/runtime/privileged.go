package runtime

// PrivilegedDriver is implemented by a driver that can run a privileged
// container (docker, nerdctl). A driver without it never runs one: the
// caller refuses a privileged workload before it reaches the driver.
type PrivilegedDriver interface {
	PrivilegedContainers() bool
}

// SupportsPrivileged reports whether driver runs privileged containers.
func SupportsPrivileged(driver Driver) bool {
	p, ok := driver.(PrivilegedDriver)
	return ok && p.PrivilegedContainers()
}
