// Web terminal client. Kept out of api.ts (already ~1000 lines) because this is
// a stateful WebSocket transport rather than another REST or SSE hook.
//
// Wire format, mirroring internal/server/api/terminal.go: terminal bytes travel
// as binary messages, structured control travels as JSON text. The byte-level
// framing to the agent lives on the server, so nothing here parses headers.

import { apiResponseError, type ProductMessage } from "./apiError";

export interface TerminalPreflight {
  enabled: boolean;
  host_enabled?: boolean;
  container_enabled?: boolean;
  allowed_cidrs?: string[];
  client_ip?: string;
  source_allowed?: boolean;
  max_mode?: "off" | "container" | "host";
  host_allowed?: boolean;
  host_reason?: string;
  host_reason_code?: string;
  host_fix?: string;
  host_step_up_required?: boolean;
  step_up_methods?: string[];
  step_up_password_set?: boolean;
  step_up_mfa_enrolled?: boolean;
  container_allowed?: boolean;
  container_reason_code?: string;
  container_fix?: string;
  idle_timeout_min: number;
  max_per_node: number;
  max_global: number;
  active_total: number;
  active_node: number;
  can_open: boolean;
  reason: string;
  reason_code?: string;
  container_supported: boolean;
  container_reason: string;
  /** Runtime selected for this node (for diagnostics and UI messaging). */
  container_runtime?: string;
  /** Capability bit required for the selected runtime's attach semantics. */
  container_capability?: string;
  guard_mode?: "enforce" | "observe" | "off";
  guard_auth_mode?: "auto" | "password" | "totp" | "password_and_totp";
  retry_after?: number;
}

export interface TerminalGuardChallenge {
  challenge_id: string;
  preview: string;
  reasons: string[];
  score: number;
  methods: string[];
  missing_factor?: string;
}

export interface TerminalGuardResolution {
  challenge_id: string;
  status: "approved" | "cancelled" | "rejected";
  error?: ProductMessage;
}

export interface TerminalInfo {
  user: string;
  uid: number;
  shell: string;
  cwd: string;
  host?: string;
}

export type TerminalTarget = "host" | "container";

// A browser cannot read the HTTP status of a failed WebSocket handshake, so the
// reason a terminal is unavailable has to be fetched before connecting.
export async function terminalPreflight(nodeUUID: string): Promise<TerminalPreflight> {
  const res = await fetch(`/api/v1/nodes/${encodeURIComponent(nodeUUID)}/terminal/settings`, {
    credentials: "include",
  });
  if (!res.ok) {
    throw await apiResponseError(res, res.status === 403 ? "Administrator permission is required" : `Unable to get terminal status (${res.status})`);
  }
  return res.json();
}

const WS_CONNECTING = 0;
const WS_OPEN = 1;
const WS_CLOSING = 2;

/**
 * The terminal WebSocket's keepalive. Once connected, the client sends
 * `{"type":"ping"}` immediately and every TERMINAL_KEEPALIVE_INTERVAL_MS; a
 * server that supports it answers `{"type":"pong"}`. Once a pong has arrived
 * (proving the server supports keepalive), each transmitted ping arms a
 * TERMINAL_KEEPALIVE_PONG_MS reply deadline (cleared on any incoming frame),
 * so a connection that hangs without a reset (leader kill, VIP failover, proxy
 * stall) is ended within TERMINAL_KEEPALIVE_IDLE_MS (interval + pong wait,
 * <= 3 s) without false disconnects during background-tab throttling or
 * foreground main-thread stalls. An older server that never answers `pong` is
 * not watched for silence, though a socket entering CLOSING/CLOSED is still
 * caught on the next ping tick or input.
 */
export const TERMINAL_KEEPALIVE_INTERVAL_MS = 1_000;
export const TERMINAL_KEEPALIVE_PONG_MS = 1_500;
export const TERMINAL_KEEPALIVE_IDLE_MS = TERMINAL_KEEPALIVE_INTERVAL_MS + TERMINAL_KEEPALIVE_PONG_MS;

export interface TerminalSocketOptions {
  nodeUUID: string;
  /** A terminal that is not a node's: its path, used instead of the node's. */
  path?: string;
  target?: TerminalTarget;
  ref?: string;
  rows: number;
  cols: number;
  onOpen?: () => void;
  onData: (bytes: Uint8Array) => void;
  onInfo?: (info: TerminalInfo) => void;
  /** cause: why a session the shell did not end was ended, as the server's product message. */
  onExit?: (code: number, reason: string, cause?: ProductMessage) => void;
  onError?: (message: string) => void;
  onClose?: (wasClean: boolean) => void;
  onGuardChallenge?: (challenge: TerminalGuardChallenge) => void;
  onGuardResolved?: (resolution: TerminalGuardResolution) => void;
  onGuardNotice?: (cause: ProductMessage) => void;
  keepalive?: { intervalMs: number; pongMs?: number; idleMs?: number };
}

export interface TerminalSocket {
  send: (data: string) => void;
  resize: (rows: number, cols: number) => void;
  verifyGuard: (challengeID: string, creds: { password?: string; totpCode?: string }) => void;
  cancelGuard: (challengeID: string) => void;
  close: () => void;
  readonly connected: boolean;
}

function socketURL(o: TerminalSocketOptions): string {
  const scheme = window.location.protocol === "https:" ? "wss:" : "ws:";
  if (o.path) return `${scheme}//${window.location.host}${o.path}?${new URLSearchParams({ rows: String(o.rows), cols: String(o.cols) })}`;
  const params = new URLSearchParams({
    target: o.target ?? "host",
    rows: String(o.rows),
    cols: String(o.cols),
  });
  if (o.ref) params.set("ref", o.ref);
  return `${scheme}//${window.location.host}/api/v1/nodes/${encodeURIComponent(o.nodeUUID)}/terminal?${params}`;
}

// openTerminalSocket connects and wires the callbacks. Authentication rides on
// the session cookie, which the browser attaches to a same-origin handshake, so
// no token appears in the URL where it would land in history and proxy logs.
export function openTerminalSocket(o: TerminalSocketOptions): TerminalSocket {
  const ws = new WebSocket(socketURL(o));
  ws.binaryType = "arraybuffer";

  const encoder = new TextEncoder();
  const intervalMs = o.keepalive?.intervalMs ?? TERMINAL_KEEPALIVE_INTERVAL_MS;
  const pongMs = o.keepalive?.pongMs
    ?? (o.keepalive?.idleMs !== undefined ? Math.max(1, o.keepalive.idleMs - intervalMs) : TERMINAL_KEEPALIVE_PONG_MS);
  let open = false;
  let closeNotified = false;
  let keepaliveStopped = false;
  let watched = false;
  let messageSeq = 0;
  let pingTimer: ReturnType<typeof setTimeout> | undefined;
  let idleTimer: ReturnType<typeof setTimeout> | undefined;
  let visibilityBound = false;

  const isHidden = () => typeof document !== "undefined" && document.hidden === true;

  const stopIdle = () => {
    if (idleTimer !== undefined) {
      clearTimeout(idleTimer);
      idleTimer = undefined;
    }
  };

  const stopPing = () => {
    if (pingTimer !== undefined) {
      clearTimeout(pingTimer);
      pingTimer = undefined;
    }
  };

  const schedulePing = () => {
    if (keepaliveStopped || closeNotified || intervalMs <= 0) return;
    stopPing();
    pingTimer = setTimeout(() => {
      pingTimer = undefined;
      sendPing();
      schedulePing();
    }, intervalMs);
  };

  const onVisibilityChange = () => {
    if (keepaliveStopped || closeNotified) return;
    if (isHidden()) {
      stopIdle();
      return;
    }
    if (open) {
      sendPing();
      schedulePing();
    }
  };

  const clearTimers = () => {
    stopPing();
    stopIdle();
    if (visibilityBound && typeof document !== "undefined") {
      document.removeEventListener("visibilitychange", onVisibilityChange);
      visibilityBound = false;
    }
  };

  const notifyClosed = (wasClean: boolean) => {
    if (closeNotified) return;
    closeNotified = true;
    keepaliveStopped = true;
    open = false;
    clearTimers();
    void fetch("/api/v1/auth/me", { credentials: "include" })
      .then(async (response) => { if (!response.ok) await apiResponseError(response, ""); })
      .catch(() => { /* A closed terminal does not establish that authentication expired. */ });
    o.onClose?.(wasClean);
  };

  const dropDead = () => {
    if (closeNotified) return;
    notifyClosed(false);
    if (ws.readyState === WS_OPEN || ws.readyState === WS_CONNECTING) {
      try {
        ws.close();
      } catch {
        // Already closing or closed.
      }
    }
  };

  const armIdle = () => {
    if (!watched || keepaliveStopped || closeNotified || isHidden() || idleTimer !== undefined) return;
    idleTimer = setTimeout(() => {
      idleTimer = undefined;
      if (keepaliveStopped || closeNotified || isHidden()) return;
      dropDead();
    }, pongMs);
  };

  const sendPing = () => {
    if (keepaliveStopped || closeNotified) return;
    if (ws.readyState >= WS_CLOSING) {
      dropDead();
      return;
    }
    if (ws.readyState === WS_OPEN) {
      if (isHidden()) {
        stopIdle();
        return;
      }
      const seqBefore = messageSeq;
      try {
        ws.send(JSON.stringify({ type: "ping" }));
      } catch {
        dropDead();
        return;
      }
      if (messageSeq === seqBefore) {
        armIdle();
      }
    }
  };

  ws.onopen = () => {
    if (keepaliveStopped || closeNotified) return;
    open = true;
    o.onOpen?.();
    if (keepaliveStopped || closeNotified) return;
    if (!visibilityBound && typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVisibilityChange);
      visibilityBound = true;
    }
    sendPing();
    schedulePing();
  };

  ws.onmessage = (ev: MessageEvent) => {
    if (closeNotified) return;
    messageSeq++;
    stopIdle();
    if (typeof ev.data === "string") {
      let msg: Record<string, unknown>;
      try {
        msg = JSON.parse(ev.data);
      } catch {
        return;
      }
      if (msg.type === "pong") {
        watched = true;
        return;
      }
      if (msg.type === "info") {
        o.onInfo?.({
          user: String(msg.user ?? ""),
          uid: Number(msg.uid ?? -1),
          shell: String(msg.shell ?? ""),
          cwd: String(msg.cwd ?? ""),
          host: msg.host ? String(msg.host) : undefined,
        });
      } else if (msg.type === "exit") {
        keepaliveStopped = true;
        clearTimers();
        const cause = msg.cause as ProductMessage | undefined;
        o.onExit?.(Number(msg.code ?? 0), String(msg.reason ?? ""), cause && typeof cause.code === "string" ? cause : undefined);
      } else if (msg.type === "error") {
        keepaliveStopped = true;
        clearTimers();
        o.onError?.(String(msg.message ?? "Terminal error"));
      } else if (msg.type === "guard_challenge") {
        o.onGuardChallenge?.({
          challenge_id: String(msg.challenge_id ?? ""),
          preview: String(msg.preview ?? ""),
          reasons: Array.isArray(msg.reasons) ? msg.reasons.map(String) : [],
          score: Number(msg.score ?? 0),
          methods: Array.isArray(msg.methods) ? msg.methods.map(String) : [],
          missing_factor: msg.missing_factor ? String(msg.missing_factor) : undefined,
        });
      } else if (msg.type === "guard_resolved") {
        const err = msg.error as ProductMessage | undefined;
        o.onGuardResolved?.({
          challenge_id: String(msg.challenge_id ?? ""),
          status: (msg.status as TerminalGuardResolution["status"]) ?? "cancelled",
          error: err && typeof err.code === "string" ? err : undefined,
        });
      } else if (msg.type === "guard_notice") {
        const cause = msg.cause as ProductMessage | undefined;
        if (cause && typeof cause.code === "string") {
          o.onGuardNotice?.(cause);
        }
      }
      return;
    }
    o.onData(new Uint8Array(ev.data as ArrayBuffer));
  };

  ws.onerror = () => {
    // The event carries no detail by design and is always followed by close;
    // letting onclose report the loss keeps the notice localized with Reconnect.
  };

  ws.onclose = (ev: CloseEvent) => {
    notifyClosed(ev.wasClean);
  };

  return {
    send(data: string) {
      if (closeNotified) return;
      if (ws.readyState >= WS_CLOSING) {
        dropDead();
        return;
      }
      if (ws.readyState === WS_OPEN) {
        try {
          ws.send(encoder.encode(data));
        } catch {
          dropDead();
        }
      }
    },
    resize(rows: number, cols: number) {
      if (closeNotified) return;
      if (ws.readyState >= WS_CLOSING) {
        dropDead();
        return;
      }
      if (ws.readyState === WS_OPEN) {
        try {
          ws.send(JSON.stringify({ type: "resize", rows, cols }));
        } catch {
          dropDead();
        }
      }
    },
    verifyGuard(challengeID: string, creds: { password?: string; totpCode?: string }) {
      if (closeNotified || ws.readyState !== WS_OPEN) return;
      try {
        ws.send(JSON.stringify({
          type: "guard_verify",
          challenge_id: challengeID,
          password: creds.password ?? "",
          totp_code: creds.totpCode ?? "",
        }));
      } catch {
        dropDead();
      }
    },
    cancelGuard(challengeID: string) {
      if (closeNotified || ws.readyState !== WS_OPEN) return;
      try {
        ws.send(JSON.stringify({ type: "guard_cancel", challenge_id: challengeID }));
      } catch {
        dropDead();
      }
    },
    close() {
      keepaliveStopped = true;
      clearTimers();
      if (ws.readyState === WS_OPEN || ws.readyState === WS_CONNECTING) {
        ws.close();
      }
    },
    get connected() {
      return open && !closeNotified && !keepaliveStopped && ws.readyState === WS_OPEN;
    },
  };
}

// TerminalSettings mirrors store.TerminalSettings. Reading and writing it goes
// through the shared api.settings() / api.putSetting() helpers rather than a
// second fetch wrapper here.
export interface TerminalSettings {
  enabled: boolean;
  host_enabled: boolean;
  container_enabled: boolean;
  allowed_cidrs: string[];
  idle_timeout_min: number;
  grace_sec: number;
  max_per_node: number;
  max_global: number;
}

export const defaultTerminalSettings: TerminalSettings = {
  enabled: true,
  host_enabled: true,
  container_enabled: true,
  allowed_cidrs: [],
  idle_timeout_min: 15,
  grace_sec: 6,
  max_per_node: 4,
  max_global: 32,
};
