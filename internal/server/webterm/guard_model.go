package webterm

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
)

//go:embed guard_model.wtg
var embeddedModelBytes []byte

const (
	// challengeProb is the score that holds a command which also shows a named
	// risk (one collectReasons can tell the operator about).
	challengeProb = 0.50
	// unexplainedProb is the score a command with no named risk needs. The text
	// score alone reaches 0.9 on ordinary lines (`history`, long assignments,
	// `nohup ./start.sh &`), so by itself it holds only the extreme end.
	unexplainedProb = 0.95
)

// Decision is the risk verdict for one pending command or paste.
type Decision int

const (
	// DecisionAllow passes the command to the PTY immediately without friction.
	DecisionAllow Decision = iota
	// DecisionChallenge holds execution before the newline and asks the operator
	// to complete fresh verification (password and/or TOTP per security policy).
	DecisionChallenge
	// DecisionTerminate immediately cuts the session and engages exponential
	// backoff for a command that runs an unmistakable attack (reverse shell,
	// miner, taking the agent credential). Looking for one never terminates.
	DecisionTerminate
)

// Assessment describes the model's evaluation of one command or pasted script.
type Assessment struct {
	Decision Decision
	Score    int     // 0..100
	Prob     float64 // 0..1
	Preview  string  // redacted, bounded excerpt for UI/audit
	Reasons  []string
	IsSevere bool
	// Downloaded is the base name (lower case) of the file the command saves a
	// remote download to, empty when it saves none.
	Downloaded string
	IsLocalEx  bool // command executes a local script/binary
}

// Model is a compact (~8.1 KB) int8-quantized linear + structural risk scorer.
type Model struct {
	Version   uint32
	HashScale float32
	HashW     [HashDim]int8
	StructW   [StructDim]float32
	Bias      float32
}

// LoadEmbedded decodes the embedded quantized model.
func LoadEmbedded() (*Model, error) {
	return DecodeModel(embeddedModelBytes)
}

// DecodeModel deserializes a WTG1 binary weight file.
func DecodeModel(data []byte) (*Model, error) {
	r := bytes.NewReader(data)
	var magic [4]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil || string(magic[:]) != "WTG1" {
		return nil, fmt.Errorf("webterm guard: invalid model header")
	}
	m := &Model{}
	if err := binary.Read(r, binary.LittleEndian, &m.Version); err != nil {
		return nil, err
	}
	if err := binary.Read(r, binary.LittleEndian, &m.HashScale); err != nil {
		return nil, err
	}
	if err := binary.Read(r, binary.LittleEndian, &m.Bias); err != nil {
		return nil, err
	}
	var flags uint8
	if err := binary.Read(r, binary.LittleEndian, &flags); err != nil {
		return nil, err
	}
	if err := binary.Read(r, binary.LittleEndian, &m.StructW); err != nil {
		return nil, err
	}
	rawHash := make([]byte, HashDim)
	if _, err := io.ReadFull(r, rawHash); err != nil {
		return nil, err
	}
	for i := 0; i < HashDim; i++ {
		m.HashW[i] = int8(rawHash[i])
	}
	return m, nil
}

// ScoreSegment computes the malicious probability of one extracted feature vector.
func (m *Model) scoreSegment(feats []sparseEntry) float64 {
	sum := float64(m.Bias)
	scale := float64(m.HashScale)
	for _, e := range feats {
		if e.idx < HashDim {
			sum += float64(m.HashW[e.idx]) * scale * float64(e.val)
		} else {
			sum += float64(m.StructW[e.idx-HashDim]) * float64(e.val)
		}
	}
	return sigmoid(sum)
}

// Evaluate scores cmd (with optional recent-download context from the same
// session) and maps it to Allow, Challenge, or Terminate.
func (m *Model) Evaluate(cmd string, recentDownload bool, isPaste bool) Assessment {
	canon := Canonicalize(activeText(cmd))
	bestProb, held, severe := 0.0, false, false
	bestSeg := canon.Normalized
	if bestSeg == "" {
		bestSeg = cmd
	}
	var bestStruct [StructDim]float32

	eval := func(seg string, isDecoded, whole bool) {
		low := strings.ToLower(seg)
		if !isDecoded && onlyInspects(low) {
			return
		}
		feats, sf := extractSegmentFeatures(seg, canon, isDecoded)
		if len(feats) == 0 {
			return
		}
		p := m.scoreSegment(feats)
		segSevere := isSevereAttack(sf, low, whole)
		segHeld := segSevere || mustHold(sf, low) || p >= unexplainedProb || (p >= challengeProb && len(namedRisks(sf)) > 0)
		// Report the segment that decides the outcome, not merely the highest score.
		if (segSevere && !severe) || (segSevere == severe && segHeld && !held) ||
			(segSevere == severe && segHeld == held && p > bestProb) {
			bestProb, bestSeg, bestStruct = p, seg, sf
		}
		severe = severe || segSevere
		held = held || segHeld
	}

	for _, seg := range canon.Segments {
		eval(seg, false, false)
	}
	if len(canon.Segments) > 1 {
		eval(canon.Normalized, false, true)
	}
	for _, dec := range canon.DecodedPayloads {
		sub := Canonicalize(dec)
		for _, subSeg := range sub.Segments {
			eval(subSeg, true, false)
		}
	}

	low := strings.ToLower(canon.Normalized)
	isLocalEx := isLocalScriptExecution(low)

	// Cross-command split-step catch: if the session recently downloaded a remote
	// file and now runs a local script or chmod+exec, raise to challenge.
	splitStepBoost := recentDownload && isLocalEx && !held
	effectiveProb := bestProb
	if splitStepBoost {
		effectiveProb = max(effectiveProb, 0.65)
		held = true
	}
	reasons := collectReasons(bestStruct, splitStepBoost, isPaste)

	score := int(math.Round(effectiveProb * 100))
	if severe && score < 95 {
		score = 95
	}

	decision := DecisionAllow
	switch {
	case severe:
		decision = DecisionTerminate
	case held:
		decision = DecisionChallenge
	}

	return Assessment{
		Decision:   decision,
		Score:      score,
		Prob:       effectiveProb,
		Preview:    redactPreview(bestSeg, 120),
		Reasons:    reasons,
		IsSevere:   severe,
		Downloaded: downloadedFile(low),
		IsLocalEx:  isLocalEx,
	}
}

// mustHold marks commands that are held whatever the scorer says: exposing the
// installation's secrets, and a start-up file that runs a hidden or in-memory
// program.
func mustHold(sf [StructDim]float32, low string) bool {
	return exposesInstallSecret(low) || (sf[10] > 0 && reStartupFile.MatchString(low))
}

// isSevereAttack marks commands that run an unmistakable intrusion: a reverse
// shell, a miner, sending the agent credential away, or an obfuscated
// decode-to-shell. Gray-zone ops like `curl https://.../install.sh | sh` stay
// in Challenge so legitimate administrators can verify and proceed.
//
// whole is set when low is every line of the input together: a shell wired up
// over several commands shows only there, while a program and a file named in
// separate commands have nothing to do with each other.
func isSevereAttack(sf [StructDim]float32, low string, whole bool) bool {
	if sf[2] > 0 || (sf[1] > 0 && sf[12] > 0) { // reverse shell, or obfuscated decode-to-exec
		return true
	}
	return !whole && (runsMiner(low) || sendsAgentCredential(low))
}

// downloadedFile returns the base name of the file a curl or wget command of
// low writes, empty when it writes none or only talks to this host.
func downloadedFile(low string) string {
	if !(containsWord(low, "curl") || containsWord(low, "wget")) ||
		strings.Contains(low, "127.0.0.1") || strings.Contains(low, "localhost") {
		return ""
	}
	fields := strings.Fields(low)
	for i, f := range fields {
		name := ""
		switch {
		case (f == "-o" || f == "--output" || f == "--output-document" || f == ">") && i+1 < len(fields):
			name = fields[i+1]
		case strings.HasPrefix(f, "--output="), strings.HasPrefix(f, "--output-document="):
			name = f[strings.IndexByte(f, '=')+1:]
		case strings.HasPrefix(f, "-o/"), strings.HasPrefix(f, "-o."):
			name = f[2:]
		case strings.HasPrefix(f, ">") && !strings.HasPrefix(f, ">&"):
			name = strings.TrimLeft(f, ">")
		}
		name = strings.Trim(name, `"';`)
		if name == "" || name == "-" || strings.HasPrefix(name, "/dev/") {
			continue
		}
		if name = urlBase(name); name != "" {
			return name
		}
	}
	return ""
}

func urlBase(name string) string {
	name, _, _ = strings.Cut(strings.Trim(name, `"';`), "?") // curl -O url
	return name[strings.LastIndexByte(name, '/')+1:]
}

// runsItsDownload reports whether the commands of low download a file and then
// run it. Downloading one thing and running another is ordinary.
func runsItsDownload(low string) bool {
	names := map[string]bool{}
	for _, seg := range splitCommandSegments(low) {
		f := stageFields(seg)
		if len(f) == 0 {
			continue
		}
		if f[0] == "curl" || f[0] == "wget" {
			if name := downloadedFile(seg); name != "" {
				names[name] = true
			}
			for _, arg := range f[1:] {
				if strings.Contains(arg, "://") { // saved under its own name
					names[urlBase(arg)] = true
				}
			}
			continue
		}
		if names[f[0]] {
			return true
		}
		if isShell(f[0]) || f[0] == "chmod" || f[0] == "source" || f[0] == "." {
			for _, arg := range f[1:] {
				if name := urlBase(arg); name != "" && names[name] {
					return true
				}
			}
		}
	}
	return false
}

// shellRunsDownload finds a download handed straight to a shell without a
// pipe: bash <(curl ...), sh -c "$(curl ...)".
var shellRunsDownload = regexp.MustCompile(`(^|[\s;&|(/])((ba|z|da|k)?sh|eval|source|\.)\s[^;|]*[<$]\(\s*(curl|wget)\s`)

func isLocalScriptExecution(low string) bool {
	fields := strings.Fields(low)
	if len(fields) == 0 {
		return false
	}
	first := fields[0]
	if strings.HasPrefix(first, "./") || strings.HasPrefix(first, "/tmp/") || strings.HasPrefix(first, "/dev/shm/") {
		return true
	}
	switch first {
	case "sh", "bash", "dash", "zsh", "source", ".":
		return len(fields) >= 2 && !strings.HasPrefix(fields[1], "-")
	case "chmod":
		return strings.Contains(low, "+x") || strings.Contains(low, "755") || strings.Contains(low, "777")
	}
	return false
}

// namedRisks returns the reason codes of the risks sf shows, at most three.
func namedRisks(sf [StructDim]float32) []string {
	type rule struct {
		idx  int
		code string
	}
	mapping := []rule{
		{2, "reverse_shell"},
		{9, "crypto_miner"},
		{8, "privilege_escalation"},
		{1, "encoded_execution"},
		{3, "remote_download_exec"},
		{0, "pipe_to_interpreter"},
		{6, "persistence_change"},
		{7, "credential_access"},
		{25, "system_account_write"},
		{24, "tunnel_or_pivot"},
		{5, "network_scan"},
		{10, "temp_dir_exec"},
		{12, "command_obfuscation"},
		{14, "log_tampering"},
		{15, "defense_evasion"},
	}
	var out []string
	for _, r := range mapping {
		if sf[r.idx] > 0 {
			out = append(out, r.code)
			if len(out) >= 3 {
				break
			}
		}
	}
	return out
}

func collectReasons(sf [StructDim]float32, splitStep, isPaste bool) []string {
	out := namedRisks(sf)
	if splitStep {
		out = append(out, "download_then_exec")
	}
	if isPaste && len(out) == 0 {
		out = append(out, "suspicious_paste")
	}
	if len(out) == 0 {
		out = append(out, "anomalous_command")
	}
	return out
}

// redactPreview trims a command to maxLen printable runes and masks bearer
// tokens or long opaque secrets before showing it in a dialog or audit row.
func redactPreview(s string, maxLen int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " ; "))
	fields := strings.Fields(s)
	for i, f := range fields {
		low := strings.ToLower(f)
		if strings.HasPrefix(low, "bearer") && i+1 < len(fields) {
			fields[i+1] = "[REDACTED]"
		}
		if strings.Contains(low, "token=") || strings.Contains(low, "password=") || strings.Contains(low, "secret=") {
			if eq := strings.IndexByte(f, '='); eq > 0 {
				fields[i] = f[:eq+1] + "[REDACTED]"
			}
		}
	}
	out := strings.Join(fields, " ")
	runes := []rune(out)
	if len(runes) > maxLen {
		return string(runes[:maxLen]) + "..."
	}
	return out
}

func sigmoid(x float64) float64 {
	if x >= 0 {
		z := math.Exp(-x)
		return 1.0 / (1.0 + z)
	}
	z := math.Exp(x)
	return z / (1.0 + z)
}
