package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/webterm"
)

// Browser-facing control messages. Terminal bytes travel as binary WebSocket
// messages; anything structured travels as JSON text. Splitting them this way
// means the frontend never parses a byte header, and the translation to and from
// the agent's frame format stays here.
type termClientMsg struct {
	Type string `json:"type"` // resize | ping
	Rows uint16 `json:"rows"`
	Cols uint16 `json:"cols"`
}

type termServerMsg struct {
	Type    string `json:"type"` // info | exit | error | pong
	User    string `json:"user,omitempty"`
	UID     *int   `json:"uid,omitempty"`
	Shell   string `json:"shell,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Host    string `json:"host,omitempty"`
	Code    *int32 `json:"code,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	// Cause, on an exit the shell did not report, says why the session
	// ended, as a code the console localizes.
	Cause *dto.ProductMessage `json:"cause,omitempty"`
}

// terminalAgentDisconnected is the cause of a session whose stream from the
// node's agent ended without the shell's exit: the path between this member
// and the node's agent was cut.
func terminalAgentDisconnected() *dto.ProductMessage {
	return &dto.ProductMessage{Code: ErrorTerminalAgentDisconnected,
		Message: "the connection to the node was interrupted, so the terminal session ended; reconnecting opens a new shell"}
}

// terminalInputFailed is the cause of a session the agent ended because the
// shell's pty took no more input (proto.TermExitInputFailed): the shell's
// side ended it, the connection to the node stands.
func terminalInputFailed() *dto.ProductMessage {
	return &dto.ProductMessage{Code: ErrorTerminalInputFailed,
		Message: "the shell on the node stopped taking input, so the terminal session ended; reconnecting opens a new shell"}
}

// terminalAccessEnded is the cause of a session the server ended because its
// caller may no longer open the terminal: told so, a revocation does not read
// as a lost connection that Reconnect would mend.
func terminalAccessEnded() *dto.ProductMessage {
	return &dto.ProductMessage{Code: ErrorTerminalAccessEnded,
		Message: "your sign-in or permission no longer allows this terminal, so the session ended; sign in again or ask an administrator for terminal access"}
}

// terminalAccessUnchecked is the cause of a session ended because the store
// could not re-check its caller: not a refusal, so Reconnect is the fix once
// the service answers again.
func terminalAccessUnchecked() *dto.ProductMessage {
	return &dto.ProductMessage{Code: ErrorTerminalAccessUnchecked,
		Message: "the server could not confirm your access to this terminal, so the session ended; reconnect once the service answers again"}
}

// endForAccess tells the browser why a re-check ended the session. It writes
// on the connection itself with a bounded wait, like the idle timeout: the
// shared writer may be held by an agent pump stuck on a slow browser, and the
// session must end at once whatever the browser does.
func endForAccess(ctx context.Context, c *websocket.Conn, access streamAccess) {
	cause := terminalAccessEnded()
	if access == streamUnchecked {
		cause = terminalAccessUnchecked()
	}
	writeTermServerMsg(ctx, c, termServerMsg{Type: "exit", Code: intPtr32(-1), Cause: cause})
}

func terminalDisabledByPolicy() *dto.ProductMessage {
	return &dto.ProductMessage{
		Code:    messages.ErrorTerminalDisabledByPolicy,
		Message: "this terminal session ended because web terminals were disabled or restricted by platform policy; re-enable the terminal setting or update webterm_max_mode in server.yaml to reconnect",
	}
}

func terminalDisconnectedByAdmin() *dto.ProductMessage {
	return &dto.ProductMessage{
		Code:    messages.ErrorTerminalDisconnectedByAdmin,
		Message: "this terminal session was disconnected by an administrator",
	}
}

func endForKick(ctx context.Context, c *websocket.Conn, reason string) {
	cause := terminalDisconnectedByAdmin()
	if reason == webterm.ReasonPolicyClosed {
		cause = terminalDisabledByPolicy()
	}
	writeTermServerMsg(ctx, c, termServerMsg{Type: "exit", Code: intPtr32(-1), Cause: cause})
}

func writeWebTermRestrictedByServerConfig(w http.ResponseWriter, target, maxMode string) {
	want := webTermModeHost
	if target == proto.TermTargetContainer {
		want = webTermModeContainer + " or " + webTermModeHost
	}
	writeProductError(w, http.StatusForbidden, messages.ErrorWebTermRestrictedByServerConfig,
		"server.yaml sets webterm_max_mode to \""+maxMode+"\", which does not allow opening a "+target+" terminal; change webterm_max_mode to "+want+" in server.yaml and restart the server",
		map[string]any{"target": target, "max_mode": maxMode})
}

const (
	// termMaxClientMsg caps a single inbound message. Keystrokes and pastes are
	// small; anything larger is a client bug or an attempt to push the agent
	// around.
	termMaxClientMsg = 1 << 20
)

var (
	errTerminalUnavailable = staticErr("terminal streaming is not available")
	errNodeOffline         = staticErr("node is not connected")
	errAgentNoTerminal     = staticErr("this node's agent does not support terminals; upgrade the agent")
	errTerminalTargetRef   = staticErr("container terminals require a container id")
	// Kept for old agents that advertise no controlled-shell capability.
	errUdockerNoContainerTerm = staticErr("runveil container shell is unavailable on this agent")
	errAgentNoContainerTerm   = staticErr("this node's agent does not support container terminals")
	errUdockerCapability      = staticErr("runveil container shell is unavailable on this agent")
)

// nodeTerminal upgrades to a WebSocket and bridges it to a pty on the node.
//
// Admission happens entirely before the upgrade: once the connection is
// hijacked there is no way to send an HTTP status, so a rejected session would
// otherwise have to be reported as a WebSocket close code that browsers surface
// poorly. Everything that can say "no" says it while this is still plain HTTP.
func (a *apiHandlers) nodeTerminal(w http.ResponseWriter, r *http.Request) {
	// The route also checks nodes.terminal; this is belt and braces for a
	// feature that hands out a root shell. It reads the identity the route's
	// check resolved before the ledger opened (requestIdentity).
	id, ok := a.requestIdentity(w, r)
	if !ok {
		return
	}
	if !a.terminalsOn(w) {
		return
	}

	uuid := chi.URLParam(r, "uuid")
	node, err := a.d.Store.NodeByUUID(uuid)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if !a.terminalNodeOnline(w, node.UUID) {
		return
	}
	// Agents predating the web terminal do not advertise webterm. Refusing
	// here produces a clear message instead of a terminal that connects and
	// then goes blank.
	if a.d.NodeCaps != nil && !hasCap(a.d.NodeCaps(node.UUID), proto.CapWebterm) {
		writeErr(w, http.StatusServiceUnavailable, unavailable(errAgentNoTerminal))
		return
	}

	target := r.URL.Query().Get("target")
	if target == "" {
		target = proto.TermTargetHost
	}
	if maxMode := a.serverSettings().WebTermMaxMode(); !webTermModeAllows(maxMode, target) {
		writeWebTermRestrictedByServerConfig(w, target, maxMode)
		return
	}
	ref := r.URL.Query().Get("ref")
	switch target {
	case proto.TermTargetHost:
		ref = "" // a host pty has nothing to reference
		if a.d.NodeCaps != nil && nodeDisabledWebTermTarget(a.d.NodeCaps(node.UUID), proto.TermTargetHost, node.RuntimeDriver) {
			writeWebTermDisabledOnNode(w, proto.TermTargetHost, node.UUID)
			return
		}
		if !a.requireStepUp(w, r, "host_terminal") {
			return
		}
	case proto.TermTargetContainer:
		if ref == "" {
			writeErr(w, http.StatusBadRequest, errTerminalTargetRef)
			return
		}
		// Refuse here rather than letting the agent reject it, so this does not
		// consume an audit record and a concurrency slot on the way to a failure.
		// udocker advertises a separate capability because its implementation is a
		// controlled shell in the workload rootfs, not a Docker-style attach.
		cap := proto.CapWebtermContainer
		if isUdockerRuntime(node.RuntimeDriver) {
			cap = proto.CapWebtermContainerUdocker
		}
		if a.d.NodeCaps == nil || !hasCap(a.d.NodeCaps(node.UUID), cap) {
			if a.d.NodeCaps != nil && nodeDisabledWebTermTarget(a.d.NodeCaps(node.UUID), proto.TermTargetContainer, node.RuntimeDriver) {
				writeWebTermDisabledOnNode(w, proto.TermTargetContainer, node.UUID)
				return
			}
			if isUdockerRuntime(node.RuntimeDriver) {
				writeErr(w, http.StatusBadRequest, errUdockerNoContainerTerm)
			} else {
				writeErr(w, http.StatusServiceUnavailable, unavailable(errAgentNoContainerTerm))
			}
			return
		}
	default:
		writeProductError(w, http.StatusBadRequest, ErrorTerminalTargetUnsupported, "unsupported terminal target: "+target, map[string]any{"target": target})
		return
	}

	access := terminalAccess{
		every: time.Second,
		check: func(checkCtx context.Context) streamAccess {
			return a.managementStreamAccess(r.WithContext(checkCtx), auth.ActionNodesTerminal)
		},
		policy: func() bool {
			return a.d.Store.TerminalSettings().Enabled &&
				webTermModeAllows(a.serverSettings().WebTermMaxMode(), target)
		},
	}
	if a.d.Bus != nil {
		sub := a.d.Bus.Subscribe(8, "management-session")
		defer sub.Close()
		access.changes = sub.C()
	}
	a.serveTerminal(w, r, webterm.Request{
		UserID: id.claims.UserID, Username: id.claims.Username, NodeUUID: node.UUID, Target: target, Ref: ref,
		BindSessions: store.BindWebTermAudit(r.Context(), a.audit(r), nil),
	}, access)
}

// terminalsOn refuses while the server has no terminals or they are switched
// off. It is asked before anything about the node, so turning the feature off
// reports exactly that rather than an incidental complaint about the node being
// offline or its agent being old. Manager.Begin checks the switch again; this
// is for precedence and a clear message, not for safety.
func (a *apiHandlers) terminalsOn(w http.ResponseWriter) bool {
	if a.d.Terminal.Open == nil || a.d.Terminal.Sessions == nil {
		writeErr(w, http.StatusServiceUnavailable, unavailable(errTerminalUnavailable))
		return false
	}
	if !a.d.Store.TerminalSettings().Enabled {
		writeErr(w, http.StatusForbidden, webterm.ErrDisabled)
		return false
	}
	return true
}

// terminalNodeOnline refuses when the node is not connected.
func (a *apiHandlers) terminalNodeOnline(w http.ResponseWriter, uuid string) bool {
	if a.d.Online == nil || a.d.Online(uuid) {
		return true
	}
	if a.nodeSessionReconnecting(uuid) {
		writeErr(w, http.StatusServiceUnavailable, messages.NodeSessionReconnectingRefusal(uuid))
	} else {
		writeErr(w, http.StatusServiceUnavailable, unavailable(errNodeOffline))
	}
	return false
}

// serveTerminal opens the session req asks for and serves it on r's connection
// until it ends. Everything about who may ask is settled.
func (a *apiHandlers) serveTerminal(w http.ResponseWriter, r *http.Request, req webterm.Request, access terminalAccess) {
	rows := termDimension(r.URL.Query().Get("rows"), 24)
	cols := termDimension(r.URL.Query().Get("cols"), 80)
	req.ClientIP = clientIP(r)
	sess, err := a.d.Terminal.Sessions.Begin(req)
	if err != nil {
		writeErr(w, terminalStatus(err), err)
		return
	}

	// Origin verification is deliberately left on. The hub skips it because its
	// peers are agents rather than browsers; here the peer is a browser, and
	// skipping it would allow cross-site WebSocket hijacking of a root shell.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{})
	if err != nil {
		_ = sess.Close(webterm.ReasonServerError)
		a.d.Log.Warn("terminal ws accept failed", "node", req.NodeUUID, "err", err)
		return
	}
	c.SetReadLimit(termMaxClientMsg)

	stream, err := a.d.Terminal.Open(req.NodeUUID, req.Target, req.Ref, rows, cols, int(sess.Grace.Seconds()))
	if err != nil {
		writeTermServerMsg(r.Context(), c, termServerMsg{Type: "error", Message: err.Error()})
		_ = c.Close(websocket.StatusInternalError, "open terminal")
		_ = sess.Close(webterm.ReasonNodeGone)
		return
	}

	reason := bridgeTerminal(r.Context(), c, stream, sess, access)
	_ = stream.Close()
	// Close the browser WebSocket before finalizing the audit record: a slow or
	// stalled store write during leader failover must not keep the browser's
	// socket open after the session has ended. Use CloseNow rather than Close
	// so a client that stops reading right after the exit frame cannot stall
	// sess.Close (slot release + audit row) for coder/websocket's 5s close
	// handshake timeout.
	_ = c.CloseNow()
	_ = sess.Close(reason)
}

// terminalStatus maps an admission failure to a status code.
func terminalStatus(err error) int {
	switch {
	case errors.Is(err, webterm.ErrDisabled):
		return http.StatusForbidden
	case errors.Is(err, webterm.ErrNodeBusy), errors.Is(err, webterm.ErrClusterBusy), errors.Is(err, webterm.ErrComputeContainerBusy):
		return http.StatusTooManyRequests
	default:
		return http.StatusInternalServerError
	}
}

// termDimension parses a window dimension, falling back to def. Values are
// clamped rather than rejected: a bad size should not deny a session, and the
// pty needs something sane regardless.
func termDimension(s string, def uint16) uint16 {
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return def
	}
	if n > 1000 {
		n = 1000
	}
	return uint16(n)
}

func hasCap(caps []string, want string) bool {
	for _, c := range caps {
		if c == want {
			return true
		}
	}
	return false
}

// clientIP returns the peer address without its port, for the audit record. The
// forwarded headers are deliberately ignored: they are client-controlled, and an
// audit trail should record the address the server actually saw.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func intPtr32(v int32) *int32 { return &v }

// terminalSettings reports whether a terminal can be opened on this node, and
// why not when it cannot.
//
// This preflight exists because browsers do not expose the HTTP status of a
// failed WebSocket handshake: without it, "disabled by an admin", "node
// offline", "agent too old" and "limit reached" would all reach the operator as
// an indistinguishable connection failure.
func (a *apiHandlers) terminalSettings(w http.ResponseWriter, r *http.Request) {
	uuid := chi.URLParam(r, "uuid")
	nodeRow, ok := a.requireNode(w, uuid)
	if !ok {
		return
	}
	cfg := a.d.Store.TerminalSettings()
	total, node := 0, 0
	if a.d.Terminal.Sessions != nil {
		total, node = a.d.Terminal.Sessions.Active(uuid)
	}

	maxMode := a.serverSettings().WebTermMaxMode()
	hostAllowedByConfig := webTermModeAllows(maxMode, proto.TermTargetHost)
	containerAllowedByConfig := webTermModeAllows(maxMode, proto.TermTargetContainer)

	canOpen, reason, reasonCode := true, "", ""
	switch {
	case a.d.Terminal.Open == nil || a.d.Terminal.Sessions == nil:
		canOpen, reason = false, errTerminalUnavailable.Error()
	case maxMode == webTermModeOff:
		canOpen = false
		reasonCode = messages.ErrorWebTermRestrictedByServerConfig
		reason = "server.yaml sets webterm_max_mode to \"off\"; change webterm_max_mode to \"container\" or \"host\" in server.yaml and restart the server"
	case !cfg.Enabled:
		canOpen, reason = false, webterm.ErrDisabled.Error()
	case a.d.Online != nil && !a.d.Online(uuid):
		canOpen, reason = false, errNodeOffline.Error()
	case a.d.NodeCaps != nil && !hasCap(a.d.NodeCaps(uuid), proto.CapWebterm):
		canOpen, reason = false, errAgentNoTerminal.Error()
	case total >= cfg.MaxGlobal:
		canOpen, reason = false, webterm.ErrClusterBusy.Error()
	case node >= cfg.MaxPerNode:
		canOpen, reason = false, webterm.ErrNodeBusy.Error()
	}

	hostAllowed := canOpen && hostAllowedByConfig
	hostReason, hostReasonCode, hostFix := reason, reasonCode, ""
	if canOpen && !hostAllowedByConfig {
		hostReasonCode = messages.ErrorWebTermRestrictedByServerConfig
		hostReason = "server.yaml sets webterm_max_mode to \"" + maxMode + "\", which does not allow host terminals; change webterm_max_mode to \"host\" in server.yaml and restart the server"
	} else if canOpen && a.d.NodeCaps != nil && nodeDisabledWebTermTarget(a.d.NodeCaps(uuid), proto.TermTargetHost, nodeRow.RuntimeDriver) {
		hostAllowed = false
		hostReasonCode = messages.ErrorWebTermDisabledOnNode
		hostFix = webTermNodeFixCommand(proto.TermTargetHost)
		hostReason = "host web terminal is disabled on this node; run `" + hostFix + "` (or `forever`) on the node"
	}

	// Container terminals are runtime-specific. Docker has a true exec/attach;
	// udocker advertises a controlled shell that starts a fresh proot process and
	// reconstructs the workload context from its persisted spec.
	containerSupported, containerReason, containerRuntime, containerCapability := a.containerTerminalPreflight(uuid, nodeRow)
	containerReasonCode, containerFix := "", ""
	if !containerAllowedByConfig {
		containerSupported = false
		containerReasonCode = messages.ErrorWebTermRestrictedByServerConfig
		containerReason = "server.yaml sets webterm_max_mode to \"" + maxMode + "\"; change webterm_max_mode to \"container\" or \"host\" in server.yaml and restart the server"
	} else if !containerSupported && a.d.NodeCaps != nil && nodeDisabledWebTermTarget(a.d.NodeCaps(uuid), proto.TermTargetContainer, nodeRow.RuntimeDriver) {
		containerReasonCode = messages.ErrorWebTermDisabledOnNode
		containerFix = webTermNodeFixCommand(proto.TermTargetContainer)
		containerReason = "container web terminal is disabled on this node; run `" + containerFix + "` (or `forever`) on the node"
	}

	out := map[string]any{
		"enabled":               cfg.Enabled,
		"max_mode":              maxMode,
		"host_allowed":          hostAllowed,
		"host_reason":           hostReason,
		"host_reason_code":      hostReasonCode,
		"host_fix":              hostFix,
		"container_allowed":     canOpen && containerAllowedByConfig && containerSupported,
		"container_reason_code": containerReasonCode,
		"container_fix":         containerFix,
		"idle_timeout_min":      cfg.IdleTimeoutMin,
		"max_per_node":          cfg.MaxPerNode,
		"max_global":            cfg.MaxGlobal,
		"active_total":          total,
		"active_node":           node,
		"can_open":              canOpen,
		"reason":                reason,
		"reason_code":           reasonCode,
		"container_supported":   containerSupported,
		"container_reason":      containerReason,
		"container_runtime":     containerRuntime,
		"container_capability":  containerCapability,
	}
	a.applyTerminalStepUpPreflight(r, out)
	writeJSON(w, http.StatusOK, out)
}

func webTermNodeFixCommand(target string) string {
	return "gpuworks-agent web-terminal --enable-" + target + " 30m"
}

func nodeDisabledWebTermTarget(caps []string, target, runtimeDriver string) bool {
	if !hasCap(caps, proto.CapWebtermPolicy) {
		return false
	}
	switch target {
	case proto.TermTargetHost:
		return !hasCap(caps, proto.CapWebtermHost)
	case proto.TermTargetContainer:
		return !hasCap(caps, proto.CapWebtermContainerAllow)
	default:
		return false
	}
}

func writeWebTermDisabledOnNode(w http.ResponseWriter, target, nodeUUID string) {
	fix := webTermNodeFixCommand(target)
	writeProductError(w, http.StatusForbidden, messages.ErrorWebTermDisabledOnNode,
		target+" web terminal is disabled on this node by local agent policy; run `"+fix+"` (or `forever`) on the node to allow it",
		map[string]any{"target": target, "node_uuid": nodeUUID, "fix": fix})
}

// containerTerminalPreflight is deliberately runtime-specific. A generic
// webterm.container bit is sufficient for runtimes with a true attach/exec
// primitive (for example Docker). udocker uses its own bit because the shell is
// simulated through a fresh proot invocation with explicit workload context;
// the UI can explain that relationship without pretending it is an attach.
func (a *apiHandlers) containerTerminalPreflight(uuid string, n *store.Node) (supported bool, reason, runtimeName, capability string) {
	if n == nil {
		var err error
		n, err = a.d.Store.NodeByUUID(uuid)
		if err != nil {
			return false, errNodeOffline.Error(), "", proto.CapWebtermContainer
		}
	}
	runtimeName = strings.ToLower(strings.TrimSpace(n.RuntimeDriver))
	if runtimeName == "" {
		runtimeName = "unknown"
	}
	if isUdockerRuntime(runtimeName) {
		capability = proto.CapWebtermContainerUdocker
		if a.d.NodeCaps == nil || !hasCap(a.d.NodeCaps(uuid), proto.CapWebtermContainerUdocker) {
			return false, errUdockerCapability.Error(), runtimeName, capability
		}
		return true, "", runtimeName, capability
	}
	capability = proto.CapWebtermContainer
	if a.d.NodeCaps == nil || !hasCap(a.d.NodeCaps(uuid), proto.CapWebtermContainer) {
		return false, errAgentNoContainerTerm.Error(), runtimeName, capability
	}
	return true, "", runtimeName, capability
}

func isUdockerRuntime(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "udocker")
}

// terminalSessionsList returns recent audit records (metadata only; no terminal
// content is ever stored).
func (a *apiHandlers) terminalSessionsList(w http.ResponseWriter, r *http.Request) {
	limit, ok := parseOptionalPositiveInt(r.URL.Query().Get("limit"))
	if !ok {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "limit must be a positive integer", map[string]any{"field": "limit", "detail": "limit must be a positive integer"})
		return
	}
	rows, err := a.d.Store.TerminalSessions(limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]dto.TerminalSession, 0, len(rows))
	for _, s := range rows {
		out = append(out, terminalSessionDTO(s))
	}
	writeJSON(w, http.StatusOK, dto.NewList(out))
}

func terminalSessionDTO(s store.TerminalSession) dto.TerminalSession {
	out := dto.TerminalSession{
		ID: s.ID, Username: s.Username, NodeUUID: s.NodeUUID, Target: s.Target, Ref: s.Ref, ClientIP: s.ClientIP,
		StartedAt: s.StartedAt, BytesIn: s.BytesIn, BytesOut: s.BytesOut, Active: s.EndedAt == nil,
	}
	if s.EndedAt != nil {
		ended := *s.EndedAt
		out.EndedAt = &ended
		out.DurationSec = int64(s.EndedAt.Sub(s.StartedAt) / time.Second)
		out.CloseReason = s.CloseReason
	}
	return out
}

// disconnectTerminalSession terminates one live web terminal session by id.
func (a *apiHandlers) disconnectTerminalSession(w http.ResponseWriter, r *http.Request) {
	idVal, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil || idVal == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "session id must be a positive integer", map[string]any{"field": "id"})
		return
	}
	disconnected := false
	if a.d.Terminal.Sessions != nil {
		disconnected = a.d.Terminal.Sessions.Disconnect(uint(idVal), webterm.ReasonAdminDisconnected)
	}
	if !disconnected {
		MarkAuditUnchanged(r.Context())
	} else if a.d.Store != nil {
		_ = a.d.Store.AppendAudit(r.Context(), a.audit(r), store.TerminalSessionAuditObject(&store.TerminalSession{ID: uint(idVal)}), store.AuditResultOK, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{"disconnected": disconnected})
}

// disconnectAllTerminalSessions terminates every live web terminal session.
func (a *apiHandlers) disconnectAllTerminalSessions(w http.ResponseWriter, r *http.Request) {
	count := 0
	if a.d.Terminal.Sessions != nil {
		count = a.d.Terminal.Sessions.DisconnectAll(webterm.ReasonAdminDisconnected)
	}
	if count == 0 {
		MarkAuditUnchanged(r.Context())
	} else if a.d.Store != nil {
		_ = a.d.Store.AppendAudit(r.Context(), a.audit(r), store.AuditObject{}, store.AuditResultOK, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{"disconnected": count})
}
