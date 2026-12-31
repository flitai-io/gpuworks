//go:build linux

package ccguest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// listenAddress is where the SSH server listens besides the loopback, "" in a
// container that is not on its node's network.
func listenAddress() string {
	address, err := os.ReadFile(accessFile(FileListen))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(address))
}

// sshClientConfig is where distributions have ssh look for more configuration.
const sshClientConfig = "/etc/ssh/ssh_config.d/gpuworks.conf"

// introducePeers has ssh in the container know its peers, by a line that names
// the node's file: that one follows the peers while the container runs. A file
// that is there stays, it may be the user's.
func introducePeers(file string) error {
	if _, err := os.Lstat(file); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, []byte("Include "+accessFile(FileSSHConfig)+"\n"), 0o644)
}
