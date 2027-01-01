package webterm

import (
	"bytes"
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

// SetEcho updates whether the remote PTY currently has local echo enabled.
// When echo is disabled (e.g. sudo/ssh password prompt), line buffering is
// cleared and paused so secrets are never inspected or retained.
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
func (s *SessionState) ObserveOutput(out []byte) {
	if !bytes.Contains(out, []byte("\x1b[?")) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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
	if p.Assessment.IsNetDown {
		s.lastDownloadAt = s.now()
	}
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

	if enforce && len(data) > MaxPasteBytes {
		return InputAction{PasteRejected: true}
	}

	// Never inspect password input (echo off) or full-screen TUI typing.
	if !s.echoEnabled || s.inAltScreen || s.model == nil {
		return InputAction{Forward: data}
	}

	now := s.now()
	recentDL := !s.lastDownloadAt.IsZero() && now.Sub(s.lastDownloadAt) <= recentDownloadWindow

	// Multi-line paste or large single-frame paste: inspect the whole payload
	// BEFORE forwarding a single byte so embedded newlines cannot execute first.
	if isMultiLineOrLargePaste(data) {
		clean := stripBracketedPaste(data)
		// Combine any previously typed prefix on the current line with the paste.
		combined := string(s.line) + string(clean)
		a := s.model.Evaluate(combined, recentDL, true)
		if a.Decision == DecisionAllow {
			if a.IsNetDown {
				s.lastDownloadAt = now
			}
			// Reset line buffer if the paste ended with a newline; otherwise keep tail.
			s.ingestPostPasteBuffer(clean)
			return InputAction{Forward: data}
		}
		if !enforce {
			if a.IsNetDown {
				s.lastDownloadAt = now
			}
			s.ingestPostPasteBuffer(clean)
			return InputAction{Forward: data, Assessment: &a}
		}
		if a.Decision == DecisionTerminate {
			return InputAction{Terminate: true, Assessment: &a}
		}
		ch := s.newChallengeLocked(a, append([]byte(nil), data...), false, now)
		return InputAction{Pending: ch, Assessment: &a}
	}

	// Interactive typing: forward normal characters immediately for native echo,
	// and hold ONLY the submit newline (\r or \n) until the line passes scoring.
	for i := 0; i < len(data); i++ {
		b := data[i]
		if b == '\r' || b == '\n' {
			cmd := string(s.line)
			// Forward any bytes preceding the newline in this same frame.
			prefix := data[:i]
			rest := data[i:]
			if len(bytes.TrimSpace(s.line)) == 0 {
				s.line = s.line[:0]
				s.cursor = 0
				return InputAction{Forward: data}
			}
			a := s.model.Evaluate(cmd, recentDL, false)
			if a.Decision == DecisionAllow {
				if a.IsNetDown {
					s.lastDownloadAt = now
				}
				s.line = s.line[:0]
				s.cursor = 0
				return InputAction{Forward: data}
			}
			if !enforce {
				if a.IsNetDown {
					s.lastDownloadAt = now
				}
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
