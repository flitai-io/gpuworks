package webterm

import (
	"slices"
	"strings"
)

// This file covers the product's own secrets: the agent's connection file, the
// server's master key and database, and the installation directories around
// them. Reading or sending them is judged by these rules, not by the scorer.

// installDirs hold the agent's connection file or the server's key and data.
var installDirs = []string{
	"/opt/gpuworks", "/opt/gpuworks/server", "/opt/gpuworks/server/data", "/opt/gpuworks/server/backups",
	"/opt/gpuworks/data", "~/gpuworks", "~/gpuworks/server", "~/gpuworks/server/data",
}

// localKeyPrograms may name the master key without showing it: backing it up on
// the same machine and fixing its permissions are documented work.
var localKeyPrograms = map[string]bool{
	"cp": true, "mv": true, "tar": true, "install": true, "chmod": true, "chown": true, "test": true, "[": true,
	"sha256sum": true, "md5sum": true, "find": true, "zip": true, "cmp": true, "wc": true,
}

// exposesInstallSecret reports whether low shows or sends the server's master
// key, or sends an installation directory off the machine.
func exposesInstallSecret(low string) bool {
	if !strings.Contains(low, "gpuworks") && !strings.Contains(low, "master.key") {
		return false
	}
	archives := map[string]bool{} // written from secrets earlier in low
	cwd := ""
	for _, seg := range splitCommandSegments(low) {
		packed := false
		for _, stage := range splitStages(seg) {
			fields := stageFields(stage)
			if len(fields) == 0 {
				continue
			}
			words := shellWords(stage)
			if fields[0] == "cd" && len(fields) > 1 {
				cwd = strings.TrimRight(fields[1], "/")
			}
			key := slices.ContainsFunc(words, func(w string) bool { return isMasterKey(w, fields[0]) })
			sends := sendsAway(fields)
			if key && (sends || !showsNothing(fields)) {
				return true
			}
			if sends && (packed || slices.ContainsFunc(words, func(w string) bool { return archives[urlBase(w)] })) {
				return true
			}
			database := slices.ContainsFunc(words, func(w string) bool { return urlBase(w) == "gpuworks.db" })
			dir := namesInstallDir(words, cwd)
			if sends && (database || dir && (fields[0] == "scp" || fields[0] == "rsync")) {
				return true
			}
			if key && fields[0] != "rm" || database && fields[0] == "cp" || (dir || database) && packs(fields) {
				packed = true
				for _, w := range words[1:] {
					base := urlBase(w)
					if base != "" && strings.ContainsAny(w, "./") && !strings.HasPrefix(w, "-") && !namesInstallDir([]string{w}, cwd) {
						archives[base] = true
					}
				}
			}
		}
		if packed && (strings.Contains(seg, "/dev/tcp/") || strings.Contains(seg, "/dev/udp/")) {
			return true
		}
	}
	return false
}

// showsNothing reports whether a stage that names the master key neither prints
// it nor takes it off the machine.
func showsNothing(fields []string) bool {
	switch fields[0] {
	case "diff":
		return slices.Contains(fields, "-q") || slices.Contains(fields, "--brief")
	case "rsync":
		return true // to this machine; sending is checked before
	}
	return metadataPrograms[fields[0]] || localKeyPrograms[fields[0]]
}

// shellWords splits low at blanks, quotes, redirections and the @ of curl's
// --data @file.
func shellWords(low string) []string {
	return strings.FieldsFunc(low, func(r rune) bool { return strings.ContainsRune(" \t\n\"'<>()=@;", r) })
}

func isMasterKey(word, program string) bool {
	if urlBase(word) != "master.key" {
		return false
	}
	if strings.Contains(word, "gpuworks") {
		return true
	}
	switch program { // cd .../data; cat master.key
	case "cat", "less", "more", "head", "tail", "base64", "xxd", "od", "strings":
		return true
	}
	return false
}

// namesInstallDir looks for an installation directory in words, which are
// relative to cwd when the same input changed directory first.
func namesInstallDir(words []string, cwd string) bool {
	for i, w := range words {
		if i > 0 && cwd != "" && !strings.HasPrefix(w, "/") && !strings.HasPrefix(w, "-") &&
			slices.Contains(installDirs, strings.TrimRight(cwd+"/"+w, "/*.")) {
			return true
		}
		if slices.Contains(installDirs, strings.TrimRight(w, "/*.")) {
			return true
		}
		if w == "gpuworks" && i > 0 && strings.TrimRight(words[i-1], "/") == "/opt" { // tar -C /opt gpuworks
			return true
		}
	}
	return false
}

// packs reports whether a stage reads a directory into an archive.
func packs(fields []string) bool {
	switch fields[0] {
	case "zip", "cpio", "7z":
		return true
	case "tar", "bsdtar":
	default:
		return false
	}
	creates := false
	for i, f := range fields[1:] {
		switch {
		case f == "--create":
			creates = true
		case strings.HasPrefix(f, "--"):
		case i == 0 || strings.HasPrefix(f, "-"):
			if strings.ContainsAny(f, "xt") && !strings.Contains(f, "/") {
				return false
			}
			creates = creates || strings.Contains(f, "c")
		}
	}
	return creates
}

// sendsAway reports whether a stage can carry its input or a named file to
// another machine.
func sendsAway(fields []string) bool {
	switch fields[0] {
	case "curl", "wget", "ssh", "socat", "sftp", "ftp", "rclone", "aws", "ossutil":
		return true
	case "openssl":
		return slices.Contains(fields, "s_client")
	case "scp", "rsync":
		return strings.Contains(fields[len(fields)-1], ":")
	}
	return isNetcat(fields[0])
}

// sendsAgentCredential reports whether one command line sends the agent's
// connection file away. Editing, copying or reading it is at most held.
func sendsAgentCredential(low string) bool {
	if !strings.Contains(low, "gpuworks-agent.conf") || onlyInspects(low) {
		return false
	}
	for _, stage := range splitStages(low) {
		f := stageFields(stage)
		if len(f) > 0 && (f[0] == "curl" || f[0] == "wget" || isNetcat(f[0])) {
			return true
		}
	}
	return strings.Contains(low, "/dev/tcp")
}
