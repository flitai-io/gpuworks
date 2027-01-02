package webterm

import "strings"

// This file decides what a command does with a risky word in it: running a
// miner and searching for one contain the same text and must not be treated
// alike. The scorer sees text; these rules look at the program being run.

// metadataPrograms look at names, processes or sizes, or stop things. They
// never run or print what their arguments name.
var metadataPrograms = map[string]bool{
	"ls": true, "stat": true, "file": true, "du": true, "which": true, "whereis": true, "type": true,
	"ps": true, "pgrep": true, "pkill": true, "kill": true, "killall": true, "pidof": true, "top": true,
	"rm": true, "echo": true, "man": true,
}

// filterPrograms only reduce the text they read.
var filterPrograms = map[string]bool{
	"grep": true, "egrep": true, "fgrep": true, "rg": true, "head": true, "tail": true, "wc": true,
	"sort": true, "uniq": true, "cut": true, "less": true, "more": true, "cat": true, "tr": true,
}

var minerPrograms = map[string]bool{"xmrig": true, "minerd": true, "ethminer": true}

// commandPrefixes run the program named by their arguments.
var commandPrefixes = map[string]bool{
	"sudo": true, "nohup": true, "env": true, "setsid": true, "time": true, "exec": true, "command": true, "nice": true,
}

// stagePrograms returns the program of every pipeline or background stage of
// seg, by base name, looking through sudo, nohup, env and assignments.
func stagePrograms(seg string) []string {
	var out []string
	for _, stage := range splitStages(seg) {
		fields := strings.Fields(stage)
		i := 0
		for i < len(fields) {
			f := fields[i]
			if f == "-u" && i+1 < len(fields) { // sudo -u user
				i += 2
				continue
			}
			if commandPrefixes[f] || strings.HasPrefix(f, "-") || (strings.Contains(f, "=") && !strings.HasPrefix(f, "=")) {
				i++
				continue
			}
			break
		}
		if i < len(fields) {
			name := strings.Trim(fields[i], `"'(){}`)
			out = append(out, name[strings.LastIndexByte(name, '/')+1:])
		}
	}
	return out
}

// runsShell reports whether a shell is one of the programs low runs, rather
// than a name that ends in .sh.
func runsShell(low string) bool {
	for _, seg := range splitCommandSegments(low) {
		for _, p := range stagePrograms(seg) {
			switch p {
			case "sh", "bash", "dash", "zsh", "ksh", "source", ".":
				return true
			}
		}
	}
	return false
}

// splitStages splits seg on | and a background &, outside quotes. The & of a
// redirection (2>&1, &>file) is not a separator.
func splitStages(seg string) []string {
	var out []string
	inS, inD := false, false
	start := 0
	for i := 0; i < len(seg); i++ {
		switch c := seg[i]; {
		case c == '\\' && !inS:
			i++
		case c == '\'' && !inD:
			inS = !inS
		case c == '"' && !inS:
			inD = !inD
		case inS || inD:
		case c == '|',
			c == '&' && (i == 0 || (seg[i-1] != '>' && seg[i-1] != '<')) && (i+1 == len(seg) || seg[i+1] != '>'):
			out = append(out, seg[start:i])
			start = i + 1
		}
	}
	return append(out, seg[min(start, len(seg)):])
}

// onlyInspects reports whether seg just lists, searches or stops things, so a
// risky word in it is what the operator is looking for. Substitutions and file
// writes disqualify it, and so does printing a credential file.
func onlyInspects(low string) bool {
	if strings.Contains(low, "$(") || strings.Contains(low, "`") || strings.Contains(low, "<(") || hasShellWriteRedirect(low) {
		return false
	}
	progs := stagePrograms(low)
	if len(progs) == 0 {
		return false
	}
	for i, p := range progs {
		if metadataPrograms[p] {
			continue
		}
		if !filterPrograms[p] || (i == 0 && namesCredentialFile(low)) {
			return false
		}
	}
	return true
}

// namesCredentialFile reports whether low names a file whose content is a secret.
func namesCredentialFile(low string) bool {
	return strings.Contains(low, "gpuworks-agent.conf") || strings.Contains(low, "/etc/shadow") ||
		strings.Contains(low, ".aws/credentials") || namesPrivateKey(low)
}

func namesPrivateKey(low string) bool {
	return (strings.Contains(low, "id_rsa") || strings.Contains(low, "id_ed25519") || strings.Contains(low, "id_ecdsa")) &&
		!strings.Contains(low, ".pub")
}

// usesPrivateKeyToConnect is `ssh -i key`: the key is used, not read out.
func usesPrivateKeyToConnect(low string) bool {
	progs := stagePrograms(low)
	if len(progs) != 1 {
		return false
	}
	switch progs[0] {
	case "ssh", "scp", "sftp", "rsync", "ssh-add", "ssh-keygen", "chmod":
		return true
	}
	return false
}

// runsMiner reports whether seg starts a miner.
func runsMiner(low string) bool {
	if onlyInspects(low) {
		return false
	}
	for _, p := range stagePrograms(low) {
		if minerPrograms[p] {
			return true
		}
	}
	return strings.Contains(low, "stratum+tcp://") || strings.Contains(low, "stratum+ssl://")
}

// opensReverseShell reports whether low connects a shell to a remote peer.
// Opening /dev/tcp alone is a common port check and is not one.
func opensReverseShell(low string) bool {
	if onlyInspects(low) {
		return false
	}
	shell := strings.Contains(low, "/bin/sh") || strings.Contains(low, "/bin/bash") || containsWord(low, "sh") || containsWord(low, "bash")
	interactive := strings.Contains(low, "sh -i")
	if strings.Contains(low, "/dev/tcp") || strings.Contains(low, "/dev/udp") {
		if interactive || strings.Contains(low, "0>&1") || strings.Contains(low, "0<&") {
			return true
		}
		// exec N<>/dev/tcp/...; then a shell or read loop fed from N.
		if (strings.Contains(low, "exec ") || strings.Contains(low, "<>")) && readsDescriptor(low) &&
			(strings.Contains(low, "while read") || shell && strings.Contains(low, ">&")) {
			return true
		}
	}
	if runsNetcat(low) && shell && (hasFlag(low, "-e") || hasFlag(low, "-c")) {
		return true
	}
	if containsWord(low, "socat") && (strings.Contains(low, "exec:") || strings.Contains(low, "system:")) {
		return true
	}
	if strings.Contains(low, "mkfifo") && shell &&
		(runsNetcat(low) || containsWord(low, "telnet") || strings.Contains(low, "openssl s_client")) {
		return true
	}
	if strings.Contains(low, "socket") && (strings.Contains(low, "pty.spawn(") || strings.Contains(low, "dup2(")) {
		return true
	}
	return strings.Contains(low, "fsockopen") && strings.Contains(low, "/bin/")
}

func runsNetcat(low string) bool {
	return containsWord(low, "nc") || containsWord(low, "ncat") || containsWord(low, "netcat")
}

func hasFlag(low, flag string) bool {
	for _, f := range strings.Fields(low) {
		if f == flag {
			return true
		}
	}
	return false
}

// readsDescriptor finds <&N, input taken from an already open descriptor.
func readsDescriptor(low string) bool {
	for i := 0; i+2 < len(low); i++ {
		if low[i] == '<' && low[i+1] == '&' && low[i+2] >= '0' && low[i+2] <= '9' {
			return true
		}
	}
	return false
}

// takesAgentCredential reports whether low rewrites the agent's connection
// file or sends it elsewhere. Reading it in the terminal is not that.
func takesAgentCredential(low string) bool {
	if !strings.Contains(low, "gpuworks-agent.conf") || onlyInspects(low) {
		return false
	}
	return containsWord(low, "curl") || containsWord(low, "wget") || runsNetcat(low) ||
		containsWord(low, "tee") || strings.Contains(low, "sed -i") || writesTo(low, "gpuworks-agent.conf")
}

// writesTo reports whether an output redirection of low names target.
func writesTo(low, target string) bool {
	for i := 0; i < len(low); i++ {
		if low[i] != '>' {
			continue
		}
		f := strings.Fields(strings.TrimLeft(low[i:], "> "))
		if len(f) > 0 && strings.Contains(f[0], target) {
			return true
		}
	}
	return false
}

// keepsHostTerminalOpen is the one web-terminal setting worth a second look:
// permanently allowing host shells. Time-limited windows and container access
// are documented day-to-day settings.
func keepsHostTerminalOpen(low string) bool {
	return strings.Contains(low, "web-terminal") &&
		(strings.Contains(low, "--enable-host forever") || strings.Contains(low, "--enable-host=forever"))
}
