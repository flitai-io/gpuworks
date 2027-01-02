package webterm

import (
	"regexp"
	"slices"
	"strings"
)

// This file decides what a command does with a risky word in it: running a
// miner and searching for one contain the same text and must not be treated
// alike. The scorer sees text; these rules look at the program being run.

// metadataPrograms look at names, processes or sizes, or stop things. They
// never run or print what their arguments name.
var metadataPrograms = map[string]bool{
	"ls": true, "stat": true, "file": true, "du": true, "which": true, "whereis": true, "type": true,
	"ps": true, "pgrep": true, "pkill": true, "kill": true, "killall": true, "pidof": true, "top": true,
	"echo": true, "man": true, "rm": true,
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
	"busybox": true, "if": true, "then": true, "do": true, "else": true, "!": true, "{": true,
}

// launchers run a program named somewhere in their arguments.
var launchers = map[string]bool{
	"su": true, "sg": true, "ssh": true, "stdbuf": true, "flock": true, "script": true, "parallel": true,
	"chrt": true, "cpulimit": true, "kubectl": true, "timeout": true, "screen": true, "tmux": true, "systemd-run": true, "strace": true, "watch": true, "xargs": true,
	"ionice": true, "taskset": true, "numactl": true, "sh": true, "bash": true, "zsh": true, "dash": true,
	"docker": true, "podman": true, "nerdctl": true,
}

// handlesFiles are programs that act on a file or service named to them
// without running it.
var handlesFiles = map[string]bool{
	"mv": true, "cp": true, "tar": true, "sha256sum": true, "md5sum": true, "chmod": true, "chown": true,
	"systemctl": true, "service": true, "find": true, "vim": true, "vi": true, "nano": true, "lsof": true, "scp": true,
}

// textPrograms take quoted arguments as text to store, print or match. An
// attack quoted to one of them is being talked about, not run.
var textPrograms = map[string]bool{
	"git": true, "echo": true, "printf": true, "logger": true, "iptables": true, "journalctl": true, "sed": true,
	"history": true, "strings": true, "tee": true,
}

// stageFields returns the words of one pipeline stage from its program on, the
// program by base name, looking through sudo, nohup, env and assignments.
func stageFields(stage string) []string {
	fields := strings.Fields(stage)
	for len(fields) > 0 {
		f := strings.TrimLeft(fields[0], "(")
		switch {
		case (f == "-u" || f == "-n" || f == "-a") && len(fields) > 1: // sudo -u user, nice -n 19, exec -a name
			fields = fields[2:]
		case f == "", commandPrefixes[f], strings.HasPrefix(f, "-"), strings.Contains(f, "=") && !strings.HasPrefix(f, "="):
			fields = fields[1:]
		default:
			return append([]string{programName(f)}, fields[1:]...)
		}
	}
	return nil
}

func programName(word string) string {
	word = strings.Trim(word, `"'(){};`)
	if strings.Count(word, "/") == 1 && strings.HasPrefix(word, "/") {
		return word // "/word" is a search typed into a pager, no program lives there
	}
	return word[strings.LastIndexByte(word, '/')+1:]
}

// stagePrograms returns the program of every pipeline or background stage.
func stagePrograms(seg string) []string {
	var out []string
	for _, stage := range splitStages(seg) {
		if f := stageFields(stage); len(f) > 0 {
			out = append(out, f[0])
		}
	}
	return out
}

func isShell(program string) bool {
	switch program {
	case "sh", "bash", "dash", "zsh", "ksh", "ash":
		return true
	}
	return false
}

// readsProgram reports whether an interpreter stage takes its program from
// standard input: it names no script and no -c, -m or -e.
func readsProgram(fields []string) bool {
	if len(fields) == 0 {
		return false
	}
	switch fields[0] {
	case "sh", "bash", "dash", "zsh", "ksh", "ash", "python", "python3", "perl", "ruby", "php", "node", "eval":
	default:
		return false
	}
	for i := 1; i < len(fields); i++ {
		f := fields[i]
		switch {
		case f == "-" || isShell(fields[0]) && f == "-s":
			return true
		case f == "-c" || f == "-m" || f == "-e" || f == "-r" || f == "-n" || f == "-ne" || f == "-pe":
			return false
		case strings.HasPrefix(f, "-"), strings.Trim(f, `\;)}"'`) == "": // the end of an enclosing -exec or quote
		case strings.ContainsAny(f, "<>"):
			if strings.HasSuffix(f, "<") || strings.HasSuffix(f, ">") {
				i++ // the redirection's target
			}
		default:
			return false // a script of its own; the input is data
		}
	}
	return true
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
	if remote := remoteCommand(low); remote != "" {
		for _, seg := range splitCommandSegments(remote) {
			if !onlyInspects(seg) {
				return false
			}
		}
		return true
	}
	if strings.Contains(low, "$(") || strings.Contains(low, "`") || strings.Contains(low, "<(") || hasShellWriteRedirect(low) ||
		strings.Contains(low, "ld_preload=") {
		return false
	}
	progs := stagePrograms(low)
	if len(progs) == 0 {
		return false
	}
	if progs[0] == "rm" && (namesCredentialFile(low) || strings.Contains(low, "_history") || strings.Contains(low, "/var/log/") || strings.Contains(low, "/etc/")) {
		return false // removing these is the risk, not the cleanup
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

// remoteCommand returns the command of `ssh host 'command'`, empty for any
// other form.
func remoteCommand(low string) string {
	low = strings.TrimSpace(low)
	if f := stageFields(low); len(f) == 0 || f[0] != "ssh" {
		return ""
	}
	q := low[len(low)-1]
	if (q != '"' && q != '\'') || strings.Count(low, string(q)) != 2 {
		return ""
	}
	before, _, _ := strings.Cut(low, string(q))
	if strings.ContainsAny(before, "|&;<>$`\"'") || strings.Contains(before, "=") {
		return ""
	}
	return low[len(before)+1 : len(low)-1]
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
	case "ssh", "sftp", "ssh-add", "ssh-keygen", "ssh-copy-id", "chmod", "chown", "vim", "vi", "nano":
		return true
	case "scp", "rsync":
		return strings.Contains(low, "-i ")
	case "cp", "mv":
		return !strings.Contains(low, ":")
	}
	return false
}

// execCommand returns the command of `docker exec [options] name command`.
func execCommand(fields []string) (string, bool) {
	i := slices.Index(fields, "exec")
	if i < 0 {
		return "", false
	}
	named := false
	for i++; i < len(fields); i++ {
		f := fields[i]
		switch {
		case f == "--":
			return strings.Join(fields[i+1:], " "), true
		case named:
			return strings.Join(fields[i:], " "), true
		case slices.Contains(execValueOptions, f):
			i++
		case !strings.HasPrefix(f, "-"):
			named = true
		}
	}
	return "", true
}

var execValueOptions = []string{"-u", "--user", "-e", "--env", "--env-file", "-w", "--workdir", "-n", "--namespace", "-c", "--container"}

// namesTarget reports whether fields[i] is the user or session a launcher works
// on, not the program it starts.
func namesTarget(fields []string, i int) bool {
	prev := fields[i-1]
	switch fields[0] {
	case "su", "sg":
		return i == 1 || prev == "-" || prev == "-l"
	case "tmux", "screen":
		return prev == "-t" || prev == "-r" || prev == "-s" || prev == "-dms"
	}
	return false
}

// runsMiner reports whether seg starts a miner: by name, through a program that
// launches another, or any program pointed at a mining pool.
func runsMiner(low string) bool {
	if remote := remoteCommand(low); remote != "" {
		for _, seg := range splitCommandSegments(remote) {
			if runsMiner(seg) {
				return true
			}
		}
		return false
	}
	if onlyInspects(low) {
		return false
	}
	for _, stage := range splitStages(low) {
		fields := stageFields(stage)
		if len(fields) == 0 || textPrograms[fields[0]] {
			continue
		}
		if minerPrograms[fields[0]] {
			return true
		}
		container := fields[0] == "docker" || fields[0] == "podman" || fields[0] == "nerdctl" || fields[0] == "kubectl"
		if inner, ok := execCommand(fields); container && ok {
			if runsMiner(inner) {
				return true
			}
			continue
		}
		if container && !containsWord(stage, "run") && !containsWord(stage, "create") {
			continue // docker rm xmrig, docker logs xmrig
		}
		for i, f := range fields[1:] {
			name := programName(strings.TrimLeft(f, "$"))
			if namesTarget(fields, i+1) {
				continue
			}
			if handlesFiles[name] || metadataPrograms[name] || filterPrograms[name] || textPrograms[name] {
				break // ssh host 'pkill xmrig', xargs mv /tmp/xmrig
			}
			if container {
				name, _, _ = strings.Cut(name, ":")
			}
			if launchers[fields[0]] && minerPrograms[name] {
				return true
			}
			if prev := fields[i]; strings.Contains(f, "stratum") && strings.Contains(f, "+") && strings.Contains(f, "://") &&
				(strings.HasPrefix(f, "-") || prev == "-o" || prev == "-p" || prev == "--url" || prev == "--pool") {
				return true
			}
		}
	}
	return false
}

var (
	// Commands read from the connection: `do $line`, `sh <&5`.
	reRunsDescriptor = regexp.MustCompile(`do\s+(eval\s+)?["']?\$|(^|[\s;&|(/"'])(ba|da|z|k)?sh\s[^;|&\n"']*<(&[0-9]|\s*/dev/(tcp|udp)/)`)
	reSocatShell     = regexp.MustCompile(`(exec|system):["']?(/\S*/)?(ba|da|z|k)?sh(\s|["',]|$)`)
)

// opensReverseShell reports whether low connects a shell to a remote peer.
// Opening /dev/tcp alone is a common port check and is not one, nor is running
// a given script on a connection.
func opensReverseShell(low string) bool {
	if onlyInspects(low) {
		return false
	}
	if strings.Contains(low, "/inet/tcp/") && strings.Contains(low, "getline") || containsWord(low, "ztcp") {
		return true // awk's and zsh's own sockets
	}
	if strings.Contains(low, "/dev/tcp") || strings.Contains(low, "/dev/udp") {
		if strings.Contains(low, "sh -i") || strings.Contains(low, "0>&1") || reRunsDescriptor.MatchString(low) {
			return true
		}
		if strings.Contains(low, "h -i >&") { // a wildcard for the shell's name
			return true
		}
	}
	stdinShell, fifo := false, strings.Contains(low, "mkfifo") || strings.Contains(low, "mknod")
	for _, seg := range splitCommandSegments(low) {
		peers := 0
		for _, stage := range splitStages(seg) {
			fields := stageFields(stage)
			if len(fields) == 0 {
				continue
			}
			p := fields[0]
			switch {
			case isShell(p) && readsProgram(fields):
				stdinShell = true
			case p == "socat":
				if reSocatShell.MatchString(stage) {
					return true
				}
			case p == "telnet", p == "openssl" && strings.Contains(stage, "s_client"), isNetcat(p):
				peers++
				if isNetcat(p) && executesShell(fields) {
					return true
				}
				if stdinShell && (peers > 1 || fifo) {
					return true
				}
			}
		}
	}
	if strings.Contains(low, "socket") && (strings.Contains(low, "pty.spawn(") || strings.Contains(low, "dup2(")) {
		return true
	}
	if strings.Contains(low, "socket") && (strings.Contains(low, `exec("/bin/`) || strings.Contains(low, `/bin/sh -i`)) {
		return true
	}
	return strings.Contains(low, "fsockopen") && (strings.Contains(low, "exec(") || strings.Contains(low, "system(") || strings.Contains(low, "proc_open("))
}

func isNetcat(p string) bool {
	return p == "nc" || p == "ncat" || p == "netcat" || strings.HasPrefix(p, "nc.")
}

// executesShell finds netcat's -e or -c naming a bare shell.
func executesShell(fields []string) bool {
	for i, f := range fields[:len(fields)-1] {
		if f != "-e" && f != "-c" && f != "--exec" && f != "--sh-exec" {
			continue
		}
		arg := fields[i+1 : i+2]
		if q := arg[0][0]; q == '"' || q == '\'' {
			arg = fields[i+1:]
			for n, w := range arg {
				if strings.HasSuffix(w, string(q)) && len(w) > 1 {
					arg = arg[:n+1]
					break
				}
			}
		}
		if !isShell(programName(arg[0])) {
			continue
		}
		bare := true // "bash recv.sh" serves a script, "bash -i" a shell
		for _, w := range arg[1:] {
			bare = bare && strings.HasPrefix(w, "-")
		}
		if bare {
			return true
		}
	}
	return false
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

// keepsHostTerminalOpen is the one web-terminal setting worth a second look:
// permanently allowing host shells. Time-limited windows and container access
// are documented day-to-day settings.
func keepsHostTerminalOpen(low string) bool {
	return strings.Contains(low, "web-terminal") &&
		(strings.Contains(low, "--enable-host forever") || strings.Contains(low, "--enable-host=forever"))
}
