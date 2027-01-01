package webterm

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"strings"
)

//go:embed guard_model.wtg
var embeddedModelBytes []byte

// Decision is the risk verdict for one pending command or paste.
type Decision int

const (
	// DecisionAllow passes the command to the PTY immediately without friction.
	DecisionAllow Decision = iota
	// DecisionChallenge holds execution before the newline and asks the operator
	// to complete fresh verification (password and/or TOTP per security policy).
	DecisionChallenge
	// DecisionTerminate immediately cuts the session and engages exponential
	// backoff for unmistakable active attacks (reverse shells, miners, credential tampering).
	DecisionTerminate
)

// Assessment describes the model's evaluation of one command or pasted script.
type Assessment struct {
	Decision  Decision
	Score     int     // 0..100
	Prob      float64 // 0..1
	Preview   string  // redacted, bounded excerpt for UI/audit
	Reasons   []string
	IsSevere  bool
	IsNetDown bool // command downloads remote content to disk (tracked in short session window)
	IsLocalEx bool // command executes a local script/binary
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
		return nil, fmt.Errorf("webtermguard: invalid model header")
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
	canon := Canonicalize(cmd)
	bestProb := 0.0
	bestSeg := canon.Normalized
	var bestStruct [StructDim]float32

	eval := func(seg string, isDecoded bool) {
		feats, sf := extractSegmentFeatures(seg, canon, isDecoded)
		if len(feats) == 0 {
			return
		}
		p := m.scoreSegment(feats)
		if p > bestProb {
			bestProb = p
			bestSeg = seg
			bestStruct = sf
		}
	}

	for _, seg := range canon.Segments {
		eval(seg, false)
	}
	if len(canon.Segments) > 1 {
		eval(canon.Normalized, false)
	}
	for _, dec := range canon.DecodedPayloads {
		sub := Canonicalize(dec)
		for _, subSeg := range sub.Segments {
			eval(subSeg, true)
		}
	}

	low := strings.ToLower(canon.Normalized)
	isNetDown := isRemoteDownloadToFile(low)
	isLocalEx := isLocalScriptExecution(low)

	// Cross-command split-step catch: if the session recently downloaded a remote
	// file and now runs a local script or chmod+exec, raise to challenge.
	splitStepBoost := recentDownload && isLocalEx && bestProb < 0.55
	effectiveProb := bestProb
	if splitStepBoost {
		effectiveProb = 0.65
	}

	// Deterministic severe-attack signatures that warrant immediate termination
	// rather than a re-auth confirmation prompt (never triggered by routine ops).
	severe := isSevereAttack(bestStruct, low)
	reasons := collectReasons(bestStruct, splitStepBoost, isPaste)

	score := int(math.Round(effectiveProb * 100))
	if severe && score < 95 {
		score = 95
	}

	decision := DecisionAllow
	switch {
	case severe:
		decision = DecisionTerminate
	case effectiveProb >= 0.50:
		decision = DecisionChallenge
	}

	return Assessment{
		Decision:  decision,
		Score:     score,
		Prob:      effectiveProb,
		Preview:   redactPreview(bestSeg, 120),
		Reasons:   reasons,
		IsSevere:  severe,
		IsNetDown: isNetDown,
		IsLocalEx: isLocalEx,
	}
}

// isSevereAttack marks unmistakable active intrusions (reverse shells, crypto
// miners, agent credential tampering, or obfuscated decode-to-shell).
// Gray-zone ops like `curl https://.../install.sh | sh` stay in Challenge so
// legitimate administrators can verify and proceed.
func isSevereAttack(sf [StructDim]float32, low string) bool {
	if sf[2] > 0 || sf[9] > 0 { // reverse_shell_primitive or miner_signature
		return true
	}
	if strings.Contains(low, "gpuworks-agent.conf") || strings.Contains(low, "node_token") {
		return true
	}
	if strings.Contains(low, "web-terminal") && strings.Contains(low, "forever") {
		return true
	}
	if sf[1] > 0 && sf[12] > 0 { // decode_to_exec combined with active obfuscation
		return true
	}
	return false
}

func isRemoteDownloadToFile(low string) bool {
	if !(containsWord(low, "curl") || containsWord(low, "wget")) {
		return false
	}
	if strings.Contains(low, "127.0.0.1") || strings.Contains(low, "localhost") {
		return false
	}
	return strings.Contains(low, " -o ") || strings.Contains(low, " -o/") ||
		strings.Contains(low, " --output") || hasShellWriteRedirect(low)
}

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

func collectReasons(sf [StructDim]float32, splitStep, isPaste bool) []string {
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
