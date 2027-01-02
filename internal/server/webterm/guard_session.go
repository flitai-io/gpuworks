package webterm

import (
	"bytes"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// MaxPasteBytes caps a single paste or multi-line input frame to prevent
	// smuggling encoded binaries through a terminal session.
	MaxPasteBytes = 64 * 1024
	// deepScanPasteBytes is the threshold above which a single frame is scanned
	// in full even before a newline arrives.
	deepScanPasteBytes = 4 * 1024
	// maxLineBuf caps per-session buffered line length.
	maxLineBuf = 8 * 1024
	// recentDownloadWindow tracks a recent remote file download within the same
	// session to catch split-step download-then-execute chains.
	recentDownloadWindow = 3 * time.Minute
)

// InputAction tells the bridge what to forward to the PTY right now and whether
// execution is held pending operator verification.
type InputAction struct {
	// Forward is the byte slice that is safe to send to the agent PTY now.
	Forward []byte
	// Pending, when non-nil, means execution of Pending.ReleaseBytes is held
	// until the operator completes verification or cancels.
	Pending *PendingChallenge
	// Terminate, when true, means the bridge must end the session immediately.
	Terminate bool
	// PasteRejected, when true, means the inbound frame exceeded MaxPasteBytes
	// and was dropped without terminating the session.
	PasteRejected bool
	// Assessment holds the scoring details whenever a risk signal fired
	// (including observe-only alerts).
	Assessment *Assessment
}

// PendingChallenge stores the withheld bytes (either a withheld newline or a
// withheld multi-line paste) awaiting operator verification.
type PendingChallenge struct {
	ID           string
	Assessment   Assessment
	ReleaseBytes []byte
	// ClearRemoteLine is true when earlier characters of the line were already
	// echoed to the remote shell, so cancelling sends Ctrl+U to clear it.
	ClearRemoteLine bool
	CreatedAt       time.Time
}

// SessionState tracks one live terminal session's pre-execution line buffer,
// TUI/echo bypass flags, and any held challenge.
type SessionState struct {
	mu              sync.Mutex
	model           *Model
	now             func() time.Time
	echoEnabled     bool
	inAltScreen     bool
	line            []byte
	cursor          int
	outTail         []byte // end of the output, see ObserveOutput
	lastDownload    string // file saved by a recent download, see Assessment.Downloaded
	lastDownloadAt  time.Time
	pending         *PendingChallenge
	nextChallengeID uint64
}

// NewSession creates per-session input gating state backed by model.
func NewSession(model *Model, now func() time.Time) *SessionState {
	if now == nil {
		now = time.Now
	}
	return &SessionState{
		model:       model,
		now:         now,
		echoEnabled: true,
	}
}

// SetEcho records whether the terminal echoes what is typed; the agent reports
// false only while a program reads a secret (sudo, ssh). Inspection and line
// buffering pause then, so a secret is never inspected or retained.
func (s *SessionState) SetEcho(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.echoEnabled = enabled
	if !enabled {
		s.line = s.line[:0]
		s.cursor = 0
	}
}

// ObserveOutput watches agent->browser bytes for ANSI alternate-screen enter
// and leave sequences (vim, htop, less, tmux) so full-screen TUI keystrokes
// are not mistaken for shell commands.
//
// It also keeps the end of the output: a sequence can be split between two
// frames, and secretPrompt reads the prompt the operator is answering.
func (s *SessionState) ObserveOutput(out []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rest := unfinishedPrivateMode(s.outTail); len(rest) > 0 {
		out = append(append([]byte(nil), rest...), out...)
	}
	s.outTail = appendTail(s.outTail, out)
	if !bytes.Contains(out, []byte("\x1b[?")) {
		return
	}
	if bytes.Contains(out, []byte("\x1b[?2004h")) {
		// bash and zsh turn bracketed paste on at each new prompt. Keys a pager
		// took before it (q in git log) are not part of the next command; anything
		// else may be a command typed ahead and stays.
		if rePagerKeys.Match(s.line) {
			s.line = s.line[:0]
			s.cursor = 0
		}
	}
	// Check enter/leave sequences in order of last appearance.
	enter := maxLastIndex(out,
		[]byte("\x1b[?1049h"),
		[]byte("\x1b[?1047h"),
		[]byte("\x1b[?47h"),
	)
	leave := maxLastIndex(out,
		[]byte("\x1b[?1049l"),
		[]byte("\x1b[?1047l"),
		[]byte("\x1b[?47l"),
	)
	if enter > leave {
		s.inAltScreen = true
		s.line = s.line[:0]
		s.cursor = 0
	} else if leave > enter {
		s.inAltScreen = false
		s.line = s.line[:0]
		s.cursor = 0
	}
}

const outTailBytes = 160

func appendTail(tail, out []byte) []byte {
	if len(out) >= outTailBytes {
		return append(tail[:0], out[len(out)-outTailBytes:]...)
	}
	tail = append(tail, out...)
	if over := len(tail) - outTailBytes; over > 0 {
		tail = append(tail[:0], tail[over:]...)
	}
	return tail
}

// unfinishedPrivateMode returns the start of an ESC[?... sequence that b ends
// in the middle of, or nil.
func unfinishedPrivateMode(b []byte) []byte {
	i := bytes.LastIndexByte(b, 0x1b)
	if i < 0 {
		return nil
	}
	const intro = "\x1b[?"
	rest := b[i:]
	if len(rest) <= len(intro) {
		if strings.HasPrefix(intro, string(rest)) {
			return rest
		}
		return nil
	}
	if !bytes.HasPrefix(rest, []byte(intro)) {
		return nil
	}
	for _, c := range rest[len(intro):] {
		if (c < '0' || c > '9') && c != ';' {
			return nil
		}
	}
	return rest
}

var (
	reCSI = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	// The echoed mask of a password being typed (sudo's pwfeedback) is allowed
	// after the prompt's colon.
	rePagerKeys    = regexp.MustCompile(`^[0-9 jkgGdfuyYnNqbBhl]*$`)
	reSecretPrompt = regexp.MustCompile(`(?i)(password|passphrase|pass phrase|passcode|verification code|mfa code|token|api key|secret|密码|口令|令牌|\bpin\b).*[:：][\s*]*$`)
)

// secretPrompt reports whether the output ends in a prompt for a secret. A
// container shell or a nested ssh keeps the node's own terminal in raw mode,
// so the agent cannot see that echo is off behind it; the prompt is what is
// left to keep a password there out of inspection.
func (s *SessionState) secretPrompt() bool {
	if len(s.line) > 0 {
		return false // the operator is editing a command that mentions one
	}
	tail := s.outTail
	if i := bytes.LastIndexAny(tail, "\r\n"); i >= 0 {
		tail = tail[i+1:]
	}
	return reSecretPrompt.Match(reCSI.ReplaceAll(tail, nil))
}

// noteDownload remembers the file a command saved.
func (s *SessionState) noteDownload(a Assessment) {
	if a.Downloaded != "" {
		s.lastDownload, s.lastDownloadAt = a.Downloaded, s.now()
	}
}

// runsRecentDownload reports whether cmd names the file downloaded a moment
// ago. Any other script or `source` run after a download is ordinary work.
func (s *SessionState) runsRecentDownload(cmd string) bool {
	return s.lastDownload != "" && s.now().Sub(s.lastDownloadAt) <= recentDownloadWindow &&
		strings.Contains(strings.ToLower(cmd), s.lastDownload)
}

func maxLastIndex(b []byte, patterns ...[]byte) int {
	best := -1
	for _, p := range patterns {
		if idx := bytes.LastIndex(b, p); idx > best {
			best = idx
		}
	}
	return best
}

// Pending returns a copy of the active challenge, if any.
func (s *SessionState) Pending() *PendingChallenge {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		return nil
	}
	cp := *s.pending
	return &cp
}

// ApprovePending releases the withheld bytes when challengeID matches.
func (s *SessionState) ApprovePending(challengeID string) ([]byte, *Assessment, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil || s.pending.ID != challengeID {
		return nil, nil, false
	}
	p := s.pending
	s.pending = nil
	s.line = s.line[:0]
	s.cursor = 0
	s.noteDownload(p.Assessment)
	a := p.Assessment
	return p.ReleaseBytes, &a, true
}

// CancelPending discards the withheld command. When ClearRemoteLine is true,
// the returned bytes contain Ctrl+U to clear the already-echoed shell line.
func (s *SessionState) CancelPending(challengeID string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil || (challengeID != "" && s.pending.ID != challengeID) {
		return nil, false
	}
	clear := s.pending.ClearRemoteLine
	s.pending = nil
	s.line = s.line[:0]
	s.cursor = 0
	if clear {
		return []byte{0x15}, true // Ctrl+U clears the current prompt line
	}
	return nil, true
}

// ProcessInput handles one browser->agent binary frame.
// When enforce is false (observe mode), risky commands are still scored and
// returned in Assessment for auditing, but all bytes are forwarded immediately.
func (s *SessionState) ProcessInput(data []byte, enforce bool) InputAction {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(data) == 0 {
		return InputAction{}
	}
	// While a challenge dialog is open, drop stray keystrokes so they cannot
	// race into the shell before verification finishes.
	if s.pending != nil {
		return InputAction{}
	}

	// Never inspect password input (echo off) or full-screen TUI typing.
	if !s.echoEnabled || s.inAltScreen || s.model == nil || s.secretPrompt() {
		return InputAction{Forward: data}
	}
	if enforce && len(data) > MaxPasteBytes {
		return InputAction{PasteRejected: true}
	}

	now := s.now()

	// Multi-line paste or large single-frame paste: inspect the whole payload
	// BEFORE forwarding a single byte so embedded newlines cannot execute first.
	if isMultiLineOrLargePaste(data) {
		clean := stripBracketedPaste(data)
		// Combine any previously typed prefix on the current line with the paste.
		combined := string(s.line) + string(clean)
		a := s.model.Evaluate(combined, s.runsRecentDownload(combined), true)
		if a.Decision == DecisionAllow {
			s.noteDownload(a)
			// Reset line buffer if the paste ended with a newline; otherwise keep tail.
			s.ingestPostPasteBuffer(clean)
			return InputAction{Forward: data}
		}
		if !enforce {
			s.noteDownload(a)
			s.ingestPostPasteBuffer(clean)
			return InputAction{Forward: data, Assessment: &a}
		}
		if a.Decision == DecisionTerminate {
			return InputAction{Terminate: true, Assessment: &a}
		}
		ch := s.newChallengeLocked(a, append([]byte(nil), data...), len(s.line) > 0, now)
		return InputAction{Pending: ch, Assessment: &a}
	}

	// Interactive typing: forward normal characters immediately for native echo,
	// and hold ONLY the submit newline (\r or \n) until the line passes scoring.
	for i := 0; i < len(data); i++ {
		b := data[i]
		if b == '\r' || b == '\n' || b == 0x0f { // Ctrl+O submits a line in readline too
			cmd := string(s.line)
			// Forward any bytes preceding the newline in this same frame.
			prefix := data[:i]
			rest := data[i:]
			if len(bytes.TrimSpace(s.line)) == 0 {
				s.line = s.line[:0]
				s.cursor = 0
				return InputAction{Forward: data}
			}
			a := s.model.Evaluate(cmd, s.runsRecentDownload(cmd), false)
			if a.Decision == DecisionAllow {
				s.noteDownload(a)
				s.line = s.line[:0]
				s.cursor = 0
				return InputAction{Forward: data}
			}
			if !enforce {
				s.noteDownload(a)
				s.line = s.line[:0]
				s.cursor = 0
				return InputAction{Forward: data, Assessment: &a}
			}
			if a.Decision == DecisionTerminate {
				s.line = s.line[:0]
				s.cursor = 0
				return InputAction{Terminate: true, Assessment: &a}
			}
			ch := s.newChallengeLocked(a, append([]byte(nil), rest...), true, now)
			return InputAction{Forward: prefix, Pending: ch, Assessment: &a}
		}
		i = s.consumeInteractiveByte(data, i)
	}
	return InputAction{Forward: data}
}

func (s *SessionState) newChallengeLocked(a Assessment, release []byte, clearRemote bool, now time.Time) *PendingChallenge {
	s.nextChallengeID++
	ch := &PendingChallenge{
		ID:              formatChallengeID(s.nextChallengeID, now),
		Assessment:      a,
		ReleaseBytes:    release,
		ClearRemoteLine: clearRemote,
		CreatedAt:       now,
	}
	s.pending = ch
	cp := *ch
	return &cp
}

func formatChallengeID(seq uint64, now time.Time) string {
	var b [32]byte
	n := 0
	const digits = "0123456789abcdef"
	v := uint64(now.UnixNano()) ^ (seq << 48)
	b[0] = 'g'
	b[1] = 'c'
	b[2] = '_'
	n = 3
	for shift := 60; shift >= 0; shift -= 4 {
		b[n] = digits[(v>>uint(shift))&0xf]
		n++
	}
	return string(b[:n])
}

func (s *SessionState) consumeInteractiveByte(data []byte, i int) int {
	b := data[i]
	switch b {
	case 0x03, 0x15: // Ctrl+C / Ctrl+U
		s.line = s.line[:0]
		s.cursor = 0
	case 0x01: // Ctrl+A (home)
		s.cursor = 0
	case 0x05: // Ctrl+E (end)
		s.cursor = len(s.line)
	case 0x0b: // Ctrl+K (delete to end)
		s.line = s.line[:s.cursor]
	case 0x17: // Ctrl+W (delete previous word)
		for s.cursor > 0 && s.line[s.cursor-1] == ' ' {
			s.deleteBeforeCursor()
		}
		for s.cursor > 0 && s.line[s.cursor-1] != ' ' {
			s.deleteBeforeCursor()
		}
	case 0x7f, 0x08: // Backspace
		s.deleteBeforeCursor()
	case 0x1b: // Escape sequences (arrows, Home/End, Delete)
		if i+2 < len(data) && data[i+1] == '[' {
			switch data[i+2] {
			case 'D': // Left
				if s.cursor > 0 {
					s.cursor--
				}
				return i + 2
			case 'C': // Right
				if s.cursor < len(s.line) {
					s.cursor++
				}
				return i + 2
			case 'A', 'B': // Up/Down history: buffer no longer matches remote line
				s.line = s.line[:0]
				s.cursor = 0
				return i + 2
			case 'H': // Home
				s.cursor = 0
				return i + 2
			case 'F': // End
				s.cursor = len(s.line)
				return i + 2
			case '3': // Delete (\x1b[3~)
				if i+3 < len(data) && data[i+3] == '~' {
					if s.cursor < len(s.line) {
						s.line = append(s.line[:s.cursor], s.line[s.cursor+1:]...)
					}
					return i + 3
				}
			}
		}
		// Skip unrecognized CSI sequence cleanly
		j := i + 1
		if j < len(data) && data[j] == '[' {
			j++
			for j < len(data) && (data[j] < 0x40 || data[j] > 0x7e) {
				j++
			}
			if j < len(data) {
				return j
			}
		}
	default:
		if b >= 0x20 || b == '\t' {
			if len(s.line) < maxLineBuf {
				s.line = append(s.line, 0)
				copy(s.line[s.cursor+1:], s.line[s.cursor:])
				s.line[s.cursor] = b
				s.cursor++
			}
		}
	}
	return i
}

func (s *SessionState) deleteBeforeCursor() {
	if s.cursor <= 0 || len(s.line) == 0 {
		return
	}
	s.line = append(s.line[:s.cursor-1], s.line[s.cursor:]...)
	s.cursor--
}

func (s *SessionState) ingestPostPasteBuffer(clean []byte) {
	if idx := bytes.LastIndexAny(clean, "\r\n"); idx >= 0 {
		tail := clean[idx+1:]
		if len(tail) > maxLineBuf {
			tail = tail[len(tail)-maxLineBuf:]
		}
		s.line = append(s.line[:0], tail...)
		s.cursor = len(s.line)
		return
	}
	if len(s.line)+len(clean) > maxLineBuf {
		s.line = s.line[:0]
		s.cursor = 0
		return
	}
	s.line = append(s.line, clean...)
	s.cursor = len(s.line)
}

func isMultiLineOrLargePaste(data []byte) bool {
	if len(data) >= deepScanPasteBytes {
		return true
	}
	if bytes.Contains(data, []byte("\x1b[200~")) {
		return true
	}
	nlCount := 0
	for i, b := range data {
		if b == '\r' || b == '\n' {
			// A newline before the very last byte means multi-line paste.
			if i < len(data)-1 {
				return true
			}
			nlCount++
		}
	}
	// A single chunk containing >= 32 printable bytes ending with \r/\n is also a paste.
	return nlCount > 0 && len(data) >= 32
}

func stripBracketedPaste(data []byte) []byte {
	out := bytes.ReplaceAll(data, []byte("\x1b[200~"), nil)
	out = bytes.ReplaceAll(out, []byte("\x1b[201~"), nil)
	return out
}
