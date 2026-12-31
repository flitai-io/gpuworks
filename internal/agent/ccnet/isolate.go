package ccnet

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// IsolatePorts keeps the containers on the bridge apart at layer 2, by setting
// every port of the bridge isolated: traffic between two containers never
// reaches the packet filter unless the kernel passes bridged packets to it,
// and an older CNI bridge plugin (1.6.1) ignores the setting EnsureCNINetwork
// makes. root is the host's file system ("/"). Ports that cannot be isolated
// are an error only when the packet filter does not see them either.
func IsolatePorts(root string) error {
	ports, err := filepath.Glob(filepath.Join(root, "sys/class/net", Bridge, "brif/*"))
	if err != nil {
		return err
	}
	var problems []error
	for _, port := range ports {
		flag := filepath.Join(port, "isolated")
		if now, err := os.ReadFile(flag); err == nil && strings.TrimSpace(string(now)) == "1" {
			continue
		}
		// Never creates the file: it is the kernel's, or there is none.
		if err := writeFlag(flag); err != nil {
			if _, gone := os.Lstat(port); errors.Is(gone, fs.ErrNotExist) {
				continue // its container stopped meanwhile
			}
			problems = append(problems, err)
		}
	}
	if len(problems) == 0 {
		return nil
	}
	filtered, err := os.ReadFile(filepath.Join(root, "proc/sys/net/bridge/bridge-nf-call-iptables"))
	if err == nil && strings.TrimSpace(string(filtered)) == "1" {
		return nil
	}
	return fmt.Errorf("containers on this node reach each other: %w", errors.Join(problems...))
}

func writeFlag(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString("1")
	return errors.Join(err, f.Close())
}
