package api

import (
	"errors"
	"net/http"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/webterm"
)

// terminalClientAddr resolves the caller's IP through TrustedProxies (the same
// resolver used by login throttling, access logs, and audit events per ADR
// 0104). (*auth.ProxyTrust).ClientAddr safely falls back to the socket peer
// when Proxies is nil.
func (a *apiHandlers) terminalClientAddr(r *http.Request) string {
	return a.sessionPolicy.Proxies.ClientAddr(r)
}

// checkTerminalPolicy enforces the unified Web Terminal access policy across
// both node terminals (host/container) and compute-container terminals:
//  1. server terminal subsystem availability (503)
//  2. global kill switch (403 WEBTERM_DISABLED)
//  3. source IP CIDR allowlist via TrustedProxies (403 WEBTERM_SOURCE_NOT_ALLOWED)
//  4. per-target switch (403 WEBTERM_HOST_DISABLED / WEBTERM_CONTAINER_DISABLED)
//  5. server.yaml ceiling webterm_max_mode (403 WEBTERM_RESTRICTED_BY_SERVER_CONFIG)
//
// Refusals are automatically recorded in the audit log by auditOutcome.
func (a *apiHandlers) checkTerminalPolicy(w http.ResponseWriter, r *http.Request, target string) (store.TerminalSettings, string, bool) {
	if a.d.Terminal.Open == nil || a.d.Terminal.Sessions == nil {
		writeErr(w, http.StatusServiceUnavailable, unavailable(errTerminalUnavailable))
		return store.TerminalSettings{}, "", false
	}
	cfg, err := a.d.Store.ReadTerminalSettings()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return store.TerminalSettings{}, "", false
	}
	if !cfg.Enabled {
		writeProductError(w, http.StatusForbidden, messages.ErrorWebTermDisabled, webterm.ErrDisabled.Error(), nil)
		return cfg, "", false
	}
	addr := a.terminalClientAddr(r)
	if !cfg.AllowsIP(addr) {
		writeProductError(w, http.StatusForbidden, messages.ErrorWebTermSourceNotAllowed,
			"web terminal access is not allowed from "+addr,
			map[string]any{"client_ip": addr, "target": target})
		return cfg, addr, false
	}
	switch target {
	case proto.TermTargetHost:
		if !cfg.HostEnabled {
			writeProductError(w, http.StatusForbidden, messages.ErrorWebTermHostDisabled,
				webterm.ErrHostDisabled.Error(), map[string]any{"target": proto.TermTargetHost})
			return cfg, addr, false
		}
	case proto.TermTargetContainer:
		if !cfg.ContainerEnabled {
			writeProductError(w, http.StatusForbidden, messages.ErrorWebTermContainerDisabled,
				webterm.ErrContainerDisabled.Error(), map[string]any{"target": proto.TermTargetContainer})
			return cfg, addr, false
		}
	}
	if maxMode := a.serverSettings().WebTermMaxMode(); !webTermModeAllows(maxMode, target) {
		writeWebTermRestrictedByServerConfig(w, target, maxMode)
		return cfg, addr, false
	}
	return cfg, addr, true
}

// terminalPolicyAllows reports whether an already-open session targeting target
// from resolved clientAddr still satisfies platform settings and server.yaml.
// A corrupt stored setting fails closed; a transient DB read error defers to
// access.check so the session closes with TERMINAL_ACCESS_UNCHECKED rather than
// falsely blaming policy.
func (a *apiHandlers) terminalPolicyAllows(target, clientAddr string) bool {
	cfg, err := a.d.Store.ReadTerminalSettings()
	if err != nil {
		return !errors.Is(err, store.ErrTerminalSettingsInvalid)
	}
	return cfg.Allows(target, clientAddr) &&
		webTermModeAllows(a.serverSettings().WebTermMaxMode(), target)
}

// writeTerminalAdmissionError writes a typed product error for webterm.Manager
// admission refusals (covering TOCTOU races between checkTerminalPolicy and
// Manager.Begin / Manager.Admits).
func writeTerminalAdmissionError(w http.ResponseWriter, err error, target, clientAddr string) {
	switch {
	case errors.Is(err, webterm.ErrDisabled):
		writeProductError(w, http.StatusForbidden, messages.ErrorWebTermDisabled, webterm.ErrDisabled.Error(), nil)
	case errors.Is(err, webterm.ErrSourceNotAllowed):
		writeProductError(w, http.StatusForbidden, messages.ErrorWebTermSourceNotAllowed,
			"web terminal access is not allowed from "+clientAddr,
			map[string]any{"client_ip": clientAddr, "target": target})
	case errors.Is(err, webterm.ErrHostDisabled):
		writeProductError(w, http.StatusForbidden, messages.ErrorWebTermHostDisabled,
			webterm.ErrHostDisabled.Error(), map[string]any{"target": proto.TermTargetHost})
	case errors.Is(err, webterm.ErrContainerDisabled):
		writeProductError(w, http.StatusForbidden, messages.ErrorWebTermContainerDisabled,
			webterm.ErrContainerDisabled.Error(), map[string]any{"target": proto.TermTargetContainer})
	default:
		writeErr(w, terminalStatus(err), err)
	}
}

// writeTerminalCIDRError maps a *webterm.CIDRError to 400
// TERMINAL_CIDR_INVALID (entry) or TERMINAL_CIDR_LIMIT (max) with typed
// parameters so the console can localize the exact reason.
func writeTerminalCIDRError(w http.ResponseWriter, err error) bool {
	var ce *webterm.CIDRError
	if !errors.As(err, &ce) {
		return false
	}
	if ce.Max > 0 {
		writeProductError(w, http.StatusBadRequest, messages.ErrorTerminalCIDRLimit, ce.Error(), map[string]any{"max": ce.Max})
		return true
	}
	writeProductError(w, http.StatusBadRequest, messages.ErrorTerminalCIDRInvalid, ce.Error(), map[string]any{"entry": ce.Entry})
	return true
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
