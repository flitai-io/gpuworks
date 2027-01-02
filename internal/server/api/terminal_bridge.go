package api

import (
	"context"
	"encoding/json"
	"net"
	"sync"
	"time"

	"github.com/coder/websocket"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/webterm"
)

// Browser-facing control messages. Terminal bytes travel as binary WebSocket
// messages; anything structured travels as JSON text. Splitting them this way
// means the frontend never parses a byte header, and the translation to and from
// the agent's frame format stays here.
type termClientMsg struct {
	Type        string `json:"type"` // resize | ping | guard_verify | guard_cancel
	Rows        uint16 `json:"rows"`
	Cols        uint16 `json:"cols"`
	ChallengeID string `json:"challenge_id,omitempty"`
	Password    string `json:"password,omitempty"`
	TOTPCode    string `json:"totp_code,omitempty"`
}

type termServerMsg struct {
	Type          string              `json:"type"` // info | exit | error | pong | guard_challenge | guard_resolved | guard_notice
	User          string              `json:"user,omitempty"`
	UID           *int                `json:"uid,omitempty"`
	Shell         string              `json:"shell,omitempty"`
	Cwd           string              `json:"cwd,omitempty"`
	Host          string              `json:"host,omitempty"`
	Code          *int32              `json:"code,omitempty"`
	Reason        string              `json:"reason,omitempty"`
	Message       string              `json:"message,omitempty"`
	Cause         *dto.ProductMessage `json:"cause,omitempty"`
	ChallengeID   string              `json:"challenge_id,omitempty"`
	Preview       string              `json:"preview,omitempty"`
	Reasons       []string            `json:"reasons,omitempty"`
	Score         int                 `json:"score,omitempty"`
	Methods       []string            `json:"methods,omitempty"`
	MissingFactor string              `json:"missing_factor,omitempty"`
	Status        string              `json:"status,omitempty"`
	Error         *dto.ProductMessage `json:"error,omitempty"`
}

// termWriter keeps the bridge's own writes in order. coder/websocket already
// takes a lock per message (one message is never split by another), and that
// lock gives up with its context; this one does not, so a write that must not
// wait behind a pump blocked on a slow browser goes on the connection itself
// (writeTermControl / writeTermServerMsg, with its bound).
type termWriter struct {
	mu sync.Mutex
	c  *websocket.Conn
}

func (tw *termWriter) write(ctx context.Context, typ websocket.MessageType, b []byte) error {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	return tw.c.Write(ctx, typ, b)
}

// terminalAccess re-checks, while a session lasts, that its caller may have it:
// every so often, and on each of changes (nil for none). policy, when set,
// re-checks whether the platform kill switch and server.yaml ceiling still
// allow the session.
type terminalAccess struct {
	check   func(context.Context) streamAccess
	policy  func() bool
	every   time.Duration
	changes <-chan bus.Event
	guard   *terminalGuardBridge
}

// bridgeTerminal pumps bytes both ways until one side ends, and reports the
// close reason for the audit record.
func bridgeTerminal(ctx context.Context, c *websocket.Conn, stream net.Conn, sess *webterm.Session, access terminalAccess) string {
	changes := access.changes
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	tw := &termWriter{c: c}

	// Agent to browser.
	agentDone := make(chan string, 1)
	go func() {
		agentDone <- pumpAgentToClient(ctx, tw, stream, sess, access.guard)
	}()

	// Browser to agent.
	clientDone := make(chan string, 1)
	go func() {
		clientDone <- pumpClientToAgent(ctx, c, tw, stream, sess, access.guard)
	}()

	// Keep database-backed revocation checks off both the I/O pumps and the
	// bridge select loop: a stalled store read during leader failover must not
	// delay delivering agentDone or closing the terminal WebSocket.
	accessFailed := make(chan streamAccess, 1)
	go func() {
		ticker := time.NewTicker(access.every)
		defer ticker.Stop()
		for {
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case _, ok := <-changes:
				if !ok {
					changes = nil
					continue
				}
			case <-ticker.C:
			}
			if ctx.Err() != nil {
				return
			}
			if access.policy != nil && !access.policy() {
				sess.Kick(webterm.ReasonPolicyClosed)
				return
			}
			if now := access.check(ctx); now != streamAllowed {
				if ctx.Err() != nil {
					return
				}
				accessFailed <- now
				return
			}
		}
	}()

	for {
		select {
		case <-sess.Kicked():
			reason := sess.KickReason()
			endForKick(ctx, c, reason)
			return reason
		case now := <-accessFailed:
			endForAccess(ctx, c, now)
			return webterm.ReasonClientClosed
		case reason := <-agentDone:
			// A browser close tears down the peer stream too, so the agent pump can
			// observe EOF at the same time as the client reader. Prefer the client
			// cause when both are already complete; otherwise an ordinary tab close
			// is mis-audited as a node/shell disconnect.
			select {
			case clientReason := <-clientDone:
				return clientReason
			default:
			}
			if reason == webterm.ReasonNodeGone {
				// Said here, before the bridge returns and its context ends:
				// the pump itself must not write after an idle timeout, a
				// revocation or a browser close has ended the session.
				writeTermServerMsg(ctx, c, termServerMsg{Type: "exit", Code: intPtr32(-1), Cause: terminalAgentDisconnected()})
			}
			return reason
		case clientReason := <-clientDone:
			// The tab closed, the socket broke, or the live command guard ended
			// the session. Closing the stream ends the agent's pty, which reaps
			// the whole terminal session on the node.
			return clientReason
		case <-sess.Expired():
			// An unattended root shell is the risk this timeout exists for.
			writeTermServerMsg(ctx, c, termServerMsg{
				Type: "exit", Reason: "idle timeout", Code: intPtr32(-1),
			})
			return webterm.ReasonIdleTimeout
		case <-ctx.Done():
			return webterm.ReasonClientClosed
		}
	}
}

// pumpAgentToClient forwards pty output and control frames to the browser.
func pumpAgentToClient(ctx context.Context, tw *termWriter, stream net.Conn, sess *webterm.Session, guard *terminalGuardBridge) string {
	fr := proto.NewTermFrameReader(stream)
	for {
		f, err := fr.Next()
		if err != nil {
			// The agent ends every session it runs with an exit frame (the
			// shell's, or a setup failure's); a stream that ends without one
			// was cut under the shell: the agent's connection to this member
			// ended (bridgeTerminal tells the browser), or this side closed
			// it (the bridge already returned and nothing more is said).
			return webterm.ReasonNodeGone
		}
		switch f.Type {
		case proto.TermData:
			guard.observeOutput(f.Payload)
			sess.AddOut(len(f.Payload))
			if err := tw.write(ctx, websocket.MessageBinary, f.Payload); err != nil {
				return webterm.ReasonClientClosed
			}
		case proto.TermEcho:
			if echo, err := proto.DecodeEcho(f.Payload); err == nil {
				guard.setEcho(echo)
			}
		case proto.TermInfo:
			var info proto.TermSessionInfo
			if json.Unmarshal(f.Payload, &info) != nil {
				continue
			}
			uid := info.UID
			// Agents run as root under systemd but as the installing user via the
			// nohup fallback, so the UI states what the shell actually is instead
			// of assuming.
			writeTermMsg(ctx, tw, termServerMsg{
				Type: "info", User: info.User, UID: &uid,
				Shell: info.Shell, Cwd: info.Cwd, Host: info.Host,
			})
		case proto.TermExit:
			code, reason, err := proto.DecodeExit(f.Payload)
			if err != nil {
				return webterm.ReasonShellExited
			}
			msg := termServerMsg{Type: "exit", Code: &code, Reason: reason}
			switch reason {
			case proto.TermExitInputFailed:
				msg.Reason, msg.Cause = "", terminalInputFailed()
				writeTermMsg(ctx, tw, msg)
				return webterm.ReasonInputFailed
			case proto.TermExitNodeWindowExpired:
				msg.Reason, msg.Cause = "", &dto.ProductMessage{
					Code:    messages.ErrorTerminalNodeWindowExpired,
					Message: "the temporary web-terminal allow window on this node expired; re-authorize on the node with gpuworks-agent web-terminal to reconnect",
				}
				writeTermMsg(ctx, tw, msg)
				return webterm.ReasonPolicyClosed
			case proto.TermExitDisabledOnNode:
				msg.Reason, msg.Cause = "", &dto.ProductMessage{
					Code:    messages.ErrorWebTermDisabledOnNode,
					Message: "web terminal was disabled on this node by local agent policy; run gpuworks-agent web-terminal on the node to re-enable",
				}
				writeTermMsg(ctx, tw, msg)
				return webterm.ReasonPolicyClosed
			}
			writeTermMsg(ctx, tw, msg)
			return webterm.ReasonShellExited
		default:
			// Ignore unknown frame types so a newer agent stays compatible.
		}
	}
}

// pumpClientToAgent forwards keystrokes, resize requests, keepalive pings,
// and live command guard challenge responses.
func pumpClientToAgent(ctx context.Context, c *websocket.Conn, tw *termWriter, stream net.Conn, sess *webterm.Session, guard *terminalGuardBridge) string {
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			return webterm.ReasonClientClosed
		}
		switch typ {
		case websocket.MessageBinary:
			// Only operator input refreshes the idle deadline. Keying it on output
			// would let `watch nvidia-smi` hold a root shell open forever.
			sess.Touch()
			if guard == nil {
				sess.AddIn(len(data))
				if err := proto.WriteTermData(stream, data); err != nil {
					return webterm.ReasonClientClosed
				}
				continue
			}
			act := guard.processInput(data)
			if act.PasteRejected {
				writeTermMsg(ctx, tw, termServerMsg{Type: "guard_notice", Cause: terminalPasteTooLarge()})
				continue
			}
			if len(act.Forward) > 0 {
				sess.AddIn(len(act.Forward))
				if err := proto.WriteTermData(stream, act.Forward); err != nil {
					return webterm.ReasonClientClosed
				}
			}
			if act.Terminate {
				cause := guard.terminateForGuard(true, act.Assessment)
				writeTermServerMsg(ctx, c, termServerMsg{Type: "exit", Code: intPtr32(-1), Cause: cause})
				return webterm.ReasonGuardTerminated
			}
			if act.Pending != nil {
				guard.auditGuardEvent(ctx, "challenge", act.Pending.Assessment)
				writeTermMsg(ctx, tw, guard.challengeMessage(act.Pending))
				continue
			}
			if act.Assessment != nil {
				guard.auditGuardEvent(ctx, "observe", *act.Assessment)
			}
		case websocket.MessageText:
			var msg termClientMsg
			if json.Unmarshal(data, &msg) != nil {
				continue
			}
			switch msg.Type {
			case "ping":
				// Keepalive from the browser: reply directly on the socket with
				// a bounded wait, without refreshing the idle deadline (only
				// operator input counts) and without touching the agent stream.
				if err := writeTermControl(ctx, c, termServerMsg{Type: "pong"}); err != nil {
					return webterm.ReasonClientClosed
				}
			case "resize":
				// A resize is the browser reporting geometry, not the operator working,
				// so it does not refresh the idle deadline.
				if err := proto.WriteTermFrame(stream, proto.TermResize, proto.EncodeResize(msg.Rows, msg.Cols)); err != nil {
					return webterm.ReasonClientClosed
				}
			case "guard_verify":
				if guard == nil {
					continue
				}
				sess.Touch()
				release, errMsg, shouldTerminate := guard.verifyChallenge(msg.ChallengeID, msg.Password, msg.TOTPCode)
				if shouldTerminate {
					var held *webterm.Assessment
					if p := guard.state.Pending(); p != nil {
						held = &p.Assessment
					}
					cause := guard.terminateForGuard(false, held)
					writeTermServerMsg(ctx, c, termServerMsg{Type: "exit", Code: intPtr32(-1), Cause: cause})
					return webterm.ReasonGuardTerminated
				}
				if errMsg != nil {
					writeTermMsg(ctx, tw, termServerMsg{Type: "guard_resolved", ChallengeID: msg.ChallengeID, Status: "rejected", Error: errMsg})
					continue
				}
				if len(release) > 0 {
					sess.AddIn(len(release))
					if err := proto.WriteTermData(stream, release); err != nil {
						return webterm.ReasonClientClosed
					}
				}
				writeTermMsg(ctx, tw, termServerMsg{Type: "guard_resolved", ChallengeID: msg.ChallengeID, Status: "approved"})
			case "guard_cancel":
				if guard == nil {
					continue
				}
				clearBytes, probing := guard.cancelChallenge(msg.ChallengeID)
				if probing != nil {
					cause := guard.terminateForGuard(false, probing)
					writeTermServerMsg(ctx, c, termServerMsg{Type: "exit", Code: intPtr32(-1), Cause: cause})
					return webterm.ReasonGuardTerminated
				}
				if len(clearBytes) > 0 {
					_ = proto.WriteTermData(stream, clearBytes)
				}
				writeTermMsg(ctx, tw, termServerMsg{Type: "guard_resolved", ChallengeID: msg.ChallengeID, Status: "cancelled"})
			}
		}
	}
}

func writeTermMsg(ctx context.Context, tw *termWriter, msg termServerMsg) {
	b, err := json.Marshal(msg)
	if err != nil {
		return
	}
	_ = tw.write(ctx, websocket.MessageText, b)
}

// writeTermControl writes one bounded control message on the connection itself.
func writeTermControl(ctx context.Context, c *websocket.Conn, msg termServerMsg) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return c.Write(ctx, websocket.MessageText, b)
}

// writeTermServerMsg writes one control message on a connection with no shared
// writer yet (before or instead of the pumps).
func writeTermServerMsg(ctx context.Context, c *websocket.Conn, msg termServerMsg) {
	_ = writeTermControl(ctx, c, msg)
}
