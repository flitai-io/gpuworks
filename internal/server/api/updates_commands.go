package api

import "path/filepath"

// hostUpgradeCommand is the command the settings page offers for a server
// that cannot upgrade itself, run as root on its host: from the channel or,
// without one, from a downloaded archive. The page shows it as sent and
// offers none when it is empty, so whether a command applies is decided here
// (GWKS-944):
//
//   - a server that upgrades itself needs none;
//   - a cluster member has none: the single-server upgrade refuses there too,
//     and the cluster is upgraded as a whole;
//   - an installed server nothing would restart has none: putting it behind
//     its supervisor is the fix, not the CLI;
//   - an install in the agent's shared root names its own binary, since
//     that root is root's and the installation is not on the PATH's usual
//     place (GWKS-919);
//   - every other blocker gets the CLI on the PATH.
func hostUpgradeCommand(blocker, installDir string, hasChannel bool) string {
	var command string
	switch {
	case blocker == "", blocker == "cluster_member":
		return ""
	case blocker == "no_service_manager" && installDir != "":
		return ""
	case blocker == "shared_root" && installDir != "":
		command = "sudo " + filepath.Join(installDir, "gpuworks") + " upgrade"
	default:
		command = "sudo gpuworks upgrade"
	}
	if !hasChannel {
		command += " --archive <file>"
	}
	return command
}

// superviseCommands are the two commands the settings page offers an
// installed server nothing would restart, the case hostUpgradeCommand gives
// none for: on its host, restart hands it to its supervisor; in a container,
// the supervised serve becomes the container's start command. Either puts it
// where the console can upgrade it. Every other server gets neither, and the
// page shows them as sent and builds none of its own (GWKS-975).
func superviseCommands(blocker, installDir string) (host, container string) {
	if blocker != "no_service_manager" || installDir == "" {
		return "", ""
	}
	binary := filepath.Join(installDir, "gpuworks")
	return binary + " restart --dir " + installDir,
		binary + " serve --supervise --config " + filepath.Join(installDir, "server.yaml")
}
