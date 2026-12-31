//go:build linux

package ccguest

import (
	"fmt"
	"log/slog"
	"os"

	"gpuworks.ai/gpuworks/internal/agent/ccguest/sshd"
)

// Main runs one part of the program inside a container and returns its exit
// code.
func Main(args []string) int {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	part := ""
	if len(args) > 0 {
		part = args[0]
	}
	var err error
	switch part {
	case partInit:
		return runInit(log, args[1:])
	case partSSH:
		setName("gpuworks-ssh")
		err = sshd.Serve(sshd.Config{
			AuthorizedKeys: accessFile(FileAuthorizedKeys), HostKey: accessFile(FileHostKey), Address: listenAddress(), PeerKey: accessFile(FilePeerKey),
			SFTP: []string{self, Subcommand, partSFTP}, SCP: []string{Path, Subcommand, partSCP},
			Started: expendable, Log: log,
		})
	case partSFTP:
		err = sshd.ServeSFTP()
	case partSCP:
		if sshd.ServeSCP(args[1:]) != nil { // the client was told why
			return 1
		}
	default:
		err = fmt.Errorf("unknown part %q; the agent runs this inside compute containers", part)
	}
	if err != nil {
		log.Error("compute container "+part, "err", err)
		return 1
	}
	return 0
}
