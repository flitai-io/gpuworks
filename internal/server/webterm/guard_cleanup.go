package webterm

import (
	"slices"
	"strings"
)

// namesMiner reports whether low mentions a miner or a mining pool.
func namesMiner(low string) bool {
	return strings.Contains(low, "stratum+tcp") || strings.Contains(low, "stratum+ssl") ||
		strings.Contains(low, "xmrig") || strings.Contains(low, "cryptonight") ||
		strings.Contains(low, "donate-level") || strings.Contains(low, "minerd") ||
		strings.Contains(low, "ethminer") || strings.Contains(low, "pool.minexmr")
}

// onlyRemovesMiner reports whether every part of low that names a miner looks
// for it, stops it, moves it away or keeps it as evidence. Cleaning a node up
// is urgent work and must not ask for a password at each step.
func onlyRemovesMiner(low string) bool {
	if strings.Contains(low, "$(") || strings.Contains(low, "`") {
		return false
	}
	ran := ranFiles(low)
	for _, seg := range splitCommandSegments(low) {
		if f := stageFields(seg); len(f) > 0 && launchers[f[0]] && strings.ContainsAny(seg, `"'`) {
			// ssh host 'pkill xmrig; rm ...'
			if !onlyRemovesMiner(strings.NewReplacer(`"`, " ", `'`, " ").Replace(seg)) {
				return false
			}
			continue
		}
		if !namesMiner(seg) {
			continue
		}
		for _, stage := range splitStages(seg) {
			if !removesOrReads(stageFields(stage), stage, ran) {
				return false
			}
		}
	}
	return true
}

func removesOrReads(fields []string, stage string, ran map[string]bool) bool {
	if len(fields) == 0 {
		return true
	}
	container := fields[0] == "docker" || fields[0] == "podman" || fields[0] == "nerdctl" || fields[0] == "kubectl"
	if inner, ok := execCommand(fields); container && ok { // docker exec web rm /tmp/xmrig
		return removesOrReads(stageFields(inner), inner, ran)
	}
	if launchers[fields[0]] && !container { // ssh host, xargs, timeout: judge what they start
		i := slices.IndexFunc(fields[1:], func(f string) bool {
			name := programName(f)
			return handlesFiles[name] || metadataPrograms[name] || filterPrograms[name] || name == "docker"
		})
		if i < 0 {
			return false
		}
		fields = append([]string{programName(fields[i+1])}, fields[i+2:]...)
	}
	has := func(words ...string) bool {
		return slices.ContainsFunc(fields[1:], func(f string) bool { return slices.Contains(words, f) })
	}
	switch p := fields[0]; p {
	case "echo", "printf", "cat":
		return !hasShellWriteRedirect(stage)
	case "tee": // saving a list of findings, not installing a service
		return !reStartupFile.MatchString(stage) && !namesAny(stage, ran)
	case "scp": // fetching a sample, not spreading it
		return !sendsAway(fields)
	case "systemctl", "service":
		return has("stop", "disable", "mask", "kill", "status", "is-active", "cat", "show") && !has("start", "enable", "restart", "unmask")
	case "docker", "podman", "nerdctl", "kubectl":
		return has("rm", "rmi", "stop", "kill", "pause", "inspect", "logs", "ps", "images", "delete", "describe", "get") &&
			!has("run", "create", "start", "apply", "exec", "restart")
	case "mv", "cp":
		return !namesAny(strings.Join(fields[1:], " "), ran) && !reStartupFile.MatchString(stage) && !strings.Contains(stage, "/bin/")
	case "chmod":
		return has("000", "0", "a-x", "-x", "u-x", "ugo-x", "400", "600", "644", "444")
	case "tar":
		return packs(fields)
	case "sed":
		return strings.Contains(stage, "/d")
	case "find":
		i := slices.Index(fields, "-exec")
		return i < 0 || i+1 < len(fields) && slices.Contains([]string{"rm", "ls", "chmod", "sha256sum", "md5sum", "file", "stat", "kill"}, fields[i+1])
	case "sha256sum", "md5sum", "chown", "lsof", "vim", "vi", "nano", "awk", "strings", "mail", "journalctl", "history", "crontab":
		return true
	}
	return metadataPrograms[fields[0]] || filterPrograms[fields[0]]
}
