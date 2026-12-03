package apps

import (
	"os"
	"strings"
)

// hostPathExists reports whether path exists on this host: the default
// Config.DevicePathExists.
func hostPathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// dropMissingDevices leaves out of a job's container options each --device
// whose host path this node does not have, and returns the options kept
// and the host paths left out. The server hands a job that declares
// rdma: true the node's RDMA verbs devices (/dev/infiniband) without
// knowing whether the node has any; docker refuses to create a container
// whose device is missing, so a node without RDMA could not start the job
// at all. Without the device the job still starts, with the rest of its
// options (the memlock limit, IPC_LOCK), and finds out itself that no RDMA
// device is there. Options other than --device pass unchanged.
func dropMissingDevices(args []string, exists func(string) bool) (kept, dropped []string) {
	kept = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		var value string
		switch {
		case arg == "--device" && i+1 < len(args):
			value = args[i+1]
		case strings.HasPrefix(arg, "--device="):
			value = strings.TrimPrefix(arg, "--device=")
		default:
			kept = append(kept, arg)
			continue
		}
		host, _, _ := strings.Cut(value, ":")
		if host != "" && !exists(host) {
			dropped = append(dropped, host)
		} else {
			kept = append(kept, arg)
			if arg == "--device" {
				kept = append(kept, value)
			}
		}
		if arg == "--device" {
			i++
		}
	}
	return kept, dropped
}
