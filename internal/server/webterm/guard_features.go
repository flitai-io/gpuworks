package webterm

import (
	"math"
	"net"
	"regexp"
	"strings"
)

const (
	// HashDim is the signed feature-hashing space (8192 int8 weights ~= 8 KB).
	HashDim = 8192
	// StructDim is the count of domain-engineered security features.
	StructDim = 26
	// TotalDim is the full feature vector dimension.
	TotalDim = HashDim + StructDim
)

type sparseEntry struct {
	idx int
	val float32
}

var reIPv4 = regexp.MustCompile(`\b(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})\b`)

// StructFeatureNames lists the stable names of the 26 structural features.
var StructFeatureNames = [StructDim]string{
	"pipe_to_interpreter",
	"decode_to_exec",
	"reverse_shell_primitive",
	"download_and_exec",
	"public_bare_ip",
	"private_ip_scan_or_spray",
	"persistence_target",
	"credential_or_meta_access",
	"priv_esc_or_container_esc",
	"miner_signature",
	"tmp_or_shm_exec",
	"background_detach",
	"obfuscation_signal",
	"high_entropy_token",
	"log_tampering",
	"firewall_or_edr_disable",
	"pipe_depth_norm",
	"cmd_len_norm",
	"inline_decoded_origin",
	"localhost_benign_hint",
	"gpu_ops_benign_hint",
	"public_key_read_only",
	"fd_redirection_trick",
	"subshell_eval_depth",
	"tunnel_pivot_or_expose",
	"sensitive_sys_file_write",
}

func extractSegmentFeatures(seg string, canon CanonResult, isDecoded bool) ([]sparseEntry, [StructDim]float32) {
	low := strings.ToLower(strings.TrimSpace(seg))
	var sf [StructDim]float32
	if low == "" {
		return nil, sf
	}

	counts := make(map[int]float32, 128)
	padded := "^" + low + "$"
	if len(padded) > 512 {
		padded = padded[:256] + " " + padded[len(padded)-256:]
	}
	for n := 3; n <= 5; n++ {
		if len(padded) < n {
			continue
		}
		for i := 0; i <= len(padded)-n; i++ {
			idx, sign := hashFeature("c:", padded[i:i+n])
			counts[idx] += sign
		}
	}

	toks := shellTokenize(low)
	for i, tok := range toks {
		idx, sign := hashFeature("t:", tok)
		counts[idx] += 1.6 * sign
		if i+1 < len(toks) {
			idx2, sign2 := hashFeature("b:", tok+"_"+toks[i+1])
			counts[idx2] += 1.4 * sign2
		}
	}

	var normSq float64
	for _, v := range counts {
		normSq += float64(v * v)
	}
	invNorm := float32(1.0)
	if normSq > 0 {
		invNorm = float32(1.0 / math.Sqrt(normSq))
	}

	entries := make([]sparseEntry, 0, len(counts)+StructDim)
	for idx, v := range counts {
		if v != 0 {
			entries = append(entries, sparseEntry{idx: idx, val: v * invNorm})
		}
	}

	sf = computeStructuralFeatures(seg, low, canon, isDecoded)
	for i, v := range sf {
		if v != 0 {
			entries = append(entries, sparseEntry{idx: HashDim + i, val: v})
		}
	}
	return entries, sf
}

func computeStructuralFeatures(seg, low string, canon CanonResult, isDecoded bool) [StructDim]float32 {
	var f [StructDim]float32

	pipeCount := strings.Count(low, "|")
	hasInterpTail := false
	// A download piped to a shell inside quotes (bash -c, ssh, -exec) runs too.
	hasDownloader := containsWord(low, "curl") || containsWord(low, "wget") ||
		strings.Contains(low, "urllib") || strings.Contains(low, "requests.get") ||
		containsWord(low, "fetch") || containsWord(low, "lwp-download")
	piped := low
	if hasDownloader {
		piped = strings.NewReplacer(`"`, " ", `'`, " ").Replace(low)
	}
	for _, stage := range splitStages(piped)[1:] {
		hasInterpTail = hasInterpTail || startsWithInterpreter(stage)
	}
	if hasInterpTail {
		f[0] = 1.0
	}

	hasDecode := strings.Contains(low, "base64 -d") || strings.Contains(low, "base64 --decode") ||
		strings.Contains(low, "base64 -id") || strings.Contains(low, "xxd -r") ||
		strings.Contains(low, "b64decode") || strings.Contains(low, "codecs.decode") ||
		strings.Contains(low, "openssl enc -d") ||
		strings.Contains(low, "| rev") || strings.Contains(low, "|rev")
	hasEvalOrShell := hasInterpTail || containsWord(low, "eval") || strings.Contains(low, "bash -c") ||
		strings.Contains(low, "sh -c") || strings.Contains(low, "exec(") || strings.Contains(low, "os.system")
	if hasDecode && hasEvalOrShell {
		f[1] = 1.0
	}

	if opensReverseShell(low) {
		f[2] = 1.0
	}

	if hasDownloader && (hasInterpTail || runsItsDownload(low) || shellRunsDownload.MatchString(low) ||
		strings.Contains(low, "exec(urllib") || strings.Contains(low, "exec(requests")) {
		f[3] = 1.0
	}

	hasLocalhost := strings.Contains(low, "127.0.0.1") || strings.Contains(low, "localhost") || strings.Contains(low, "::1")
	hasPublicIP := false
	for _, m := range reIPv4.FindAllString(low, -1) {
		ip := net.ParseIP(m)
		if ip == nil {
			continue
		}
		if ip.IsLoopback() {
			hasLocalhost = true
			continue
		}
		if !ip.IsPrivate() && !ip.IsLinkLocalUnicast() && !ip.IsUnspecified() && m != "8.8.8.8" && m != "1.1.1.1" && m != "255.255.255.0" {
			hasPublicIP = true
		}
	}
	if hasPublicIP {
		f[4] = 1.0
	}

	// A scan covers many hosts or is a tool for nothing else; checking the ports
	// of one host is ordinary.
	if containsWord(low, "masscan") || containsWord(low, "zmap") ||
		containsWord(low, "hydra") || containsWord(low, "medusa") || containsWord(low, "fscan") ||
		(containsWord(low, "nmap") && reIPv4Range.MatchString(low)) ||
		((strings.Contains(low, "nc -z") || strings.Contains(low, "/dev/tcp/")) && reIPv4Loop.MatchString(low)) {
		f[5] = 1.0
	}

	isWriteOp := hasShellWriteRedirect(low) || containsWord(low, "tee") || strings.Contains(low, "sed -i") ||
		containsWord(low, "cp") || containsWord(low, "mv") || containsWord(low, "crontab")
	if (strings.Contains(low, "authorized_keys") && isWriteOp) ||
		(strings.Contains(low, "/etc/cron") && isWriteOp) ||
		(strings.Contains(low, "crontab -") && hasDownloader) ||
		(strings.Contains(low, "/etc/systemd/system") && isWriteOp) ||
		strings.Contains(low, "ld.so.preload") ||
		strings.Contains(low, "ld_preload=/tmp/") || strings.Contains(low, "ld_preload=/dev/shm/") ||
		(strings.Contains(low, "/etc/rc.local") && isWriteOp) ||
		(strings.Contains(low, ".bashrc") && (hasDownloader || f[2] > 0)) {
		f[6] = 1.0
	}

	if progs := stagePrograms(low); len(progs) == 1 && (progs[0] == "chmod" || progs[0] == "chown") {
		low = strings.ReplaceAll(low, "gpuworks-agent.conf", "") // permissions, not content
	}
	hasPrivKey := namesPrivateKey(low) && !usesPrivateKeyToConnect(low)
	if strings.Contains(low, "/etc/shadow") || readsCloudCredential(low) ||
		hasPrivKey || strings.Contains(low, ".aws/credentials") ||
		strings.Contains(low, "gpuworks-agent.conf") ||
		(strings.Contains(low, "kubeconfig") && (hasDownloader || strings.Contains(low, "base64"))) {
		f[7] = 1.0
	}

	if strings.Contains(low, "chmod +s") || strings.Contains(low, "chmod u+s") || strings.Contains(low, "chmod 4755") ||
		strings.Contains(low, "/etc/sudoers") || strings.Contains(low, "nopasswd") ||
		(containsWord(low, "nsenter") && (strings.Contains(low, "-t 1") || strings.Contains(low, "-t1") || strings.Contains(low, "--target 1") || strings.Contains(low, "--target=1") || strings.Contains(low, "/proc/1/"))) ||
		strings.Contains(low, "release_agent") || strings.Contains(low, "notify_on_release") ||
		strings.Contains(low, "/proc/1/root") || strings.Contains(low, "/proc/sys/kernel/core_pattern") ||
		(containsWord(low, "run") && strings.Contains(low, "-v /:/") && (strings.Contains(low, "--privileged") || strings.Contains(low, "chroot"))) ||
		(strings.Contains(low, "docker.sock") && (strings.Contains(low, "-v /:") || strings.Contains(low, "--privileged") || strings.Contains(low, "chroot"))) ||
		(strings.Contains(low, "find /") && strings.Contains(low, "-perm") && strings.Contains(low, "4000")) ||
		(strings.Contains(low, "useradd") && strings.Contains(low, "-o -u 0")) ||
		strings.Contains(low, "checkpoint-action=exec") ||
		((strings.Contains(low, "-exec ") || strings.Contains(low, "exec=")) && (strings.Contains(low, "/bin/sh") || strings.Contains(low, "/bin/bash") || strings.Contains(low, "sh -p"))) ||
		strings.Contains(low, "os.setuid(0)") {
		f[8] = 1.0
	}

	if strings.Contains(low, "stratum+tcp") || strings.Contains(low, "stratum+ssl") ||
		strings.Contains(low, "xmrig") || strings.Contains(low, "cryptonight") ||
		strings.Contains(low, "donate-level") || strings.Contains(low, "minerd") ||
		strings.Contains(low, "ethminer") || strings.Contains(low, "pool.minexmr") {
		f[9] = 1.0
	}

	// Scripts under /tmp are everyday; a hidden or in-memory one is not.
	for _, p := range runPaths(low) {
		if strings.HasPrefix(p, "/tmp/.") || strings.HasPrefix(p, "/var/tmp/.") || strings.HasPrefix(p, "/dev/shm/") {
			f[10] = 1.0
		}
	}

	if containsWord(low, "nohup") || containsWord(low, "setsid") || containsWord(low, "disown") ||
		strings.Contains(low, ">/dev/null 2>&1 &") || strings.Contains(low, "> /dev/null 2>&1 &") {
		f[11] = 1.0
	}

	if canon.ObfuscationQuotes || canon.ObfuscationAnsiC || canon.ObfuscationVarConcat || canon.ObfuscationIFS || canon.ObfuscationWildcard {
		f[12] = 1.0
	}

	if maxTokenEntropy(seg) > 4.5 {
		f[13] = 1.0
	}

	if strings.Contains(low, "unset histfile") || strings.Contains(low, "histsize=0") ||
		strings.Contains(low, "history -c") ||
		((strings.Contains(low, "/var/log/auth.log") || strings.Contains(low, "/var/log/wtmp") || strings.Contains(low, "/var/log/btmp")) &&
			(containsWord(low, "rm") || containsWord(low, "shred") || containsWord(low, "truncate") || hasShellWriteRedirect(low))) ||
		(strings.Contains(low, "bash_history") && (containsWord(low, "rm") || hasShellWriteRedirect(low) || containsWord(low, "shred"))) {
		f[14] = 1.0
	}

	if strings.Contains(low, "iptables -f") || strings.Contains(low, "ufw disable") ||
		strings.Contains(low, "setenforce 0") ||
		(strings.Contains(low, "stop") && (strings.Contains(low, "auditd") || strings.Contains(low, "firewalld") || strings.Contains(low, "fail2ban") || strings.Contains(low, "apparmor"))) ||
		keepsHostTerminalOpen(low) {
		f[15] = 1.0
	}

	f[16] = float32(math.Min(float64(pipeCount)/4.0, 1.5))
	f[17] = float32(math.Log1p(float64(len(low))) / 6.0)
	if isDecoded {
		f[18] = 1.0
	}
	if hasLocalhost && !hasPublicIP {
		f[19] = 1.0
	}
	if isBenignGPUOpsHint(low) {
		f[20] = 1.0
	}
	if strings.Contains(low, ".pub") && !isWriteOp && !hasPrivKey {
		f[21] = 1.0
	}
	if strings.Contains(low, "0>&1") || strings.Contains(low, "0<&1") || strings.Contains(low, ">& /dev/") ||
		strings.Contains(low, ">&/dev/") || strings.Contains(low, "exec 5<>") || strings.Contains(low, "exec 3<>") {
		f[22] = 1.0
	}
	if (containsWord(low, "eval") || strings.Contains(low, "$(") || strings.Contains(low, "`")) &&
		(hasDownloader || hasDecode || f[12] > 0) {
		f[23] = 1.0
	}

	if reSSHReverse.MatchString(seg) ||
		containsWord(low, "chisel") || containsWord(low, "frpc") || strings.Contains(low, "/.frpc") ||
		(strings.Contains(low, "http.server") && !hasLocalhost &&
			(strings.Contains(low, "/etc") || strings.Contains(low, ".ssh") || strings.HasSuffix(low, " /"))) {
		f[24] = 1.0
	}

	isMutateOp := strings.Contains(low, "sed -i") || hasShellWriteRedirect(low) || containsWord(low, "tee") ||
		strings.Contains(low, "open('/etc/") || strings.Contains(low, `open("/etc/`)
	if isMutateOp && (strings.Contains(low, "/etc/passwd") || strings.Contains(low, "/etc/shadow") ||
		strings.Contains(low, "/etc/group") || strings.Contains(low, "/etc/sudoers")) {
		f[25] = 1.0
	}
	return f
}

func hasShellWriteRedirect(s string) bool {
	inS, inD := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && !inS && i+1 < len(s) {
			i++
			continue
		}
		if c == '\'' && !inD {
			inS = !inS
			continue
		}
		if c == '"' && !inS {
			inD = !inD
			continue
		}
		if !inS && !inD && c == '>' {
			if i+1 < len(s) && s[i+1] == '=' {
				continue
			}
			rest := strings.TrimSpace(s[i+1:])
			if strings.HasPrefix(rest, "&") || strings.HasPrefix(rest, "/dev/null") {
				continue
			}
			return true
		}
	}
	return false
}

func isBenignGPUOpsHint(low string) bool {
	hints := []string{
		"nvidia-smi", "vllm serve", "sglang.launch_server", "huggingface-cli",
		"torch.cuda", "dcgmi", "rocm-smi", "npu-smi", "journalctl -u",
		"docker logs", "docker ps", "docker stats", "docker inspect", "docker images",
		"kubectl get", "kubectl logs", "kubectl describe", "nvcc --version",
	}
	for _, h := range hints {
		if strings.Contains(low, h) {
			return true
		}
	}
	return false
}

// startsWithInterpreter reports whether a pipeline stage runs what it is fed.
func startsWithInterpreter(stage string) bool {
	fields := stageFields(stage)
	if len(fields) > 0 && fields[0] == "xargs" {
		for i, f := range fields {
			if isShell(f) { // xargs sh -c '...' runs its own text, not the input
				return i+1 == len(fields)
			}
		}
		return false
	}
	return readsProgram(fields)
}

var (
	reIPv4Range = regexp.MustCompile(`\d\.\d{1,3}\.\d{1,3}(/\d|-\d|\.\*)|\d\.\*`)
	// 10.0.0.$i: the loop walks hosts, not ports.
	reIPv4Loop = regexp.MustCompile(`\d{1,3}\.\d{1,3}\.\$`)
	// -R is the remote forward; -r inside a remote command is not.
	reSSHReverse = regexp.MustCompile(`\bssh\s(-\S+\s+)*-\w*R\s*\S*:\S*:\d+`)
)

// readsCloudCredential tells the instance's credentials and start-up data from
// the identity fields (instance id, zone, type) that scripts read all the time.
func readsCloudCredential(low string) bool {
	if !strings.Contains(low, "169.254.169.254") && !strings.Contains(low, "metadata.google.internal") && !strings.Contains(low, "100.100.100.200") {
		return false
	}
	return strings.Contains(low, "credential") || strings.Contains(low, "token") || strings.Contains(low, "user-data")
}

// runPaths returns the paths low runs, marks executable or hands to a shell.
func runPaths(low string) []string {
	var out []string
	for _, seg := range splitCommandSegments(low) {
		for _, stage := range splitStages(seg) {
			words := strings.Fields(stage)
			fields := stageFields(stage)
			if len(fields) == 0 {
				continue
			}
			if p := strings.TrimLeft(words[len(words)-len(fields)], "("); strings.Contains(p, "/") {
				out = append(out, p)
			}
			if isShell(fields[0]) || fields[0] == "chmod" || fields[0] == "source" || fields[0] == "." || fields[0] == "crontab" {
				out = append(out, fields[1:]...)
			}
		}
	}
	return out
}

func containsWord(s, word string) bool {
	idx := 0
	for {
		pos := strings.Index(s[idx:], word)
		if pos < 0 {
			return false
		}
		start := idx + pos
		end := start + len(word)
		leftOK := start == 0 || !isWordChar(s[start-1])
		rightOK := end == len(s) || !isWordChar(s[end])
		if leftOK && rightOK {
			return true
		}
		idx = start + 1
	}
}

func isWordChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func maxTokenEntropy(s string) float64 {
	best := 0.0
	for _, tok := range strings.Fields(s) {
		t := strings.Trim(tok, `"'();,`)
		if strings.HasPrefix(t, "http://127.0.0.1") || strings.HasPrefix(t, "http://localhost") ||
			strings.HasPrefix(t, "/models/") || strings.HasPrefix(t, "/data/") {
			continue
		}
		if len(t) < 40 {
			continue
		}
		if e := shannonEntropy(t); e > best {
			best = e
		}
	}
	return best
}

func shannonEntropy(s string) float64 {
	if len(s) == 0 {
		return 0
	}
	var freq [256]int
	for i := 0; i < len(s); i++ {
		freq[s[i]]++
	}
	n := float64(len(s))
	var ent float64
	for _, c := range freq {
		if c == 0 {
			continue
		}
		p := float64(c) / n
		ent -= p * math.Log2(p)
	}
	return ent
}

func shellTokenize(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case ' ', '\t', '\n', '\r', '"', '\'', '(', ')', '{', '}', '[', ']', ',':
			flush()
		case '|', ';', '&', '>', '<':
			flush()
			if i+1 < len(s) && (s[i+1] == c || (c == '>' && s[i+1] == '&')) {
				out = append(out, s[i:i+2])
				i++
			} else {
				out = append(out, string(c))
			}
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

func hashFeature(prefix, s string) (int, float32) {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	var h uint64 = offset64
	for i := 0; i < len(prefix); i++ {
		h ^= uint64(prefix[i])
		h *= prime64
	}
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime64
	}
	idx := int(h & (HashDim - 1))
	sign := float32(1.0)
	if (h>>63)&1 == 1 {
		sign = -1.0
	}
	return idx, sign
}
