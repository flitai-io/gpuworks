// Package ccguest is what the platform runs inside a compute container (ADR
// 0173): the init process, which keeps the container up and runs the image's
// program when it is asked to, and an SSH server, so that any image can be
// logged in to. Both are this agent's own executable, bound read-only into the
// container: it is static, so it needs nothing of the image, and it is built
// for the node's CPU already.
//
// The node's side of it is here too: how the container is to be started, and
// how the end of the program is told from outside.
package ccguest

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
)

// Subcommand is the agent's subcommand that Main serves.
const Subcommand = "compute-container"

// The parts of Main.
const (
	partInit = "init"
	partSSH  = "ssh"
	partSFTP = "sftp"
	partSCP  = "scp"
)

// Path is where the container has the agent's executable.
const Path = "/etc/gpuworks/init"

// The files of proto.ComputeContainerAccessDir the SSH server reads, on every
// login, so that a change needs no restart.
const (
	FileAuthorizedKeys = "authorized_keys"
	FileHostKey        = "ssh_host_key"

	// Those of a container on its node's network: what ssh in it needs to reach
	// its peers, and the address besides the loopback its SSH server listens on.
	FileSSHConfig  = "ssh_config"
	FileKnownHosts = "known_hosts"
	FilePeerKey    = "peer_key"
	FileListen     = "ssh_listen"
)

func accessFile(name string) string { return filepath.Join(proto.ComputeContainerAccessDir, name) }

// Command is what a container runs to have program beside the SSH server; no
// program leaves it at that.
func Command(program []string) []string {
	return slices.Concat([]string{Path, Subcommand, partInit}, program)
}

// VolumeDirEnv names, in the container, where its data volume is.
const VolumeDirEnv = "GPUWORKS_VOLUME_DIR"

// DNSEnv names, in a privileged container, the node's DNS servers, separated by
// commas. Docker in it cannot use the container's own, which answers only there.
const DNSEnv = "GPUWORKS_DNS"

// OOMScoreAdj is what the container is started with. When it is out of memory
// the kernel then kills something of the user's and not this program, which
// would end the container. What the user runs is set back to 0 (expendable).
const OOMScoreAdj = -900

// endedPrefix starts the init process's name (/proc/<pid>/comm) once the
// program ended; its exit code follows. The name is all the node reads of the
// container for it: no command is run and no file of the container's opened.
const endedPrefix = "gw-ended:"

func endedName(code int) string { return endedPrefix + strconv.Itoa(code) }

// Ended is the exit code of the program that ended in the container whose init
// process has this name.
func Ended(comm string) (code int, ended bool) {
	text, ok := strings.CutPrefix(strings.TrimSpace(comm), endedPrefix)
	if !ok {
		return 0, false
	}
	code, err := strconv.Atoi(text)
	return code, err == nil && code >= 0 && code <= 255
}
