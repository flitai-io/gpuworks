//go:build unix

package agentconf

import (
	"os"
	"syscall"
)

// preserveOwner copies the uid/gid of dst (if it exists) onto tmp so running
// `gpuworks-agent web-terminal` as root on a `--run-as <user>` installation
// does not replace a user-readable 0600 config file with a root-owned one.
func preserveOwner(dst, tmp string) {
	info, err := os.Stat(dst)
	if err != nil {
		return
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return
	}
	_ = os.Chown(tmp, int(st.Uid), int(st.Gid))
}
