// Web terminal client. Kept out of api.ts (already ~1000 lines) because this is
// a stateful WebSocket transport rather than another REST or SSE hook.
//
// Wire format, mirroring internal/server/api/terminal.go: terminal bytes travel
// as binary messages, structured control travels as JSON text. The byte-level
// framing to the agent lives on the server, so nothing here parses headers.

import { apiResponseError, type ProductMessage } from "./apiError";

export interface TerminalPreflight {
  enabled: boolean;
  idle_timeout_min: number;
  max_per_node: number;
  max_global: number;
  active_total: number;
  active_node: number;
  can_open: boolean;
  reason: string;
  container_supported: boolean;
  container_reason: string;
  /** Runtime selected for this node (for diagnostics and UI messaging). */
  container_runtime?: string;
  /** Capability bit required for the selected runtime's attach semantics. */
  container_capability?: string;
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
 * (proving the server supports keepalive), a connection that delivers no frame
 * of any kind for TERMINAL_KEEPALIVE_IDLE_MS is treated as dead and ended at
 * once: a connection that hangs without a reset (as after a leader kill, VIP
 * failover or proxy stall) otherwise stays silent until TCP gives up. An older
 * server that never answers `pong` is not watched for silence, though a socket
 * that enters CLOSING/CLOSED is still caught on the next ping tick or input.
 */
export const TERMINAL_KEEPALIVE_INTERVAL_MS = 1_000;
export const TERMINAL_KEEPALIVE_IDLE_MS = 2_500;

export interface TerminalSocketOptions {
  nodeUUID: string;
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
  keepalive?: { intervalMs: number; idleMs: number };
}

export interface TerminalSocket {
  send: (data: string) => void;
  resize: (rows: number, cols: number) => void;
  close: () => void;
  readonly connected: boolean;
}

function socketURL(o: TerminalSocketOptions): string {
  const scheme = window.location.protocol === "https:" ? "wss:" : "ws:";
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
  const idleMs = o.keepalive?.idleMs ?? TERMINAL_KEEPALIVE_IDLE_MS;
  let open = false;
  let closeNotified = false;
  let watched = false;
  let pingTimer: ReturnType<typeof setInterval> | undefined;
  let idleTimer: ReturnType<typeof setTimeout> | undefined;

  const clearTimers = () => {
    if (pingTimer !== undefined) {
      clearInterval(pingTimer);
      pingTimer = undefined;
    }
    if (idleTimer !== undefined) {
      clearTimeout(idleTimer);
      idleTimer = undefined;
    }
  };

  const notifyClosed = (wasClean: boolean) => {
    if (closeNotified) return;
    closeNotified = true;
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
    if (!watched || closeNotified) return;
    if (idleTimer !== undefined) clearTimeout(idleTimer);
    idleTimer = setTimeout(dropDead, idleMs);
  };

  const sendPing = () => {
    if (closeNotified) return;
    if (ws.readyState >= WS_CLOSING) {
      dropDead();
      return;
    }
    if (ws.readyState === WS_OPEN) {
      try {
        ws.send(JSON.stringify({ type: "ping" }));
      } catch {
        dropDead();
      }
    }
  };

  ws.onopen = () => {
    if (closeNotified) return;
    open = true;
    o.onOpen?.();
    sendPing();
    if (!closeNotified && pingTimer === undefined && intervalMs > 0) {
      pingTimer = setInterval(sendPing, intervalMs);
    }
  };

  ws.onmessage = (ev: MessageEvent) => {
    if (closeNotified) return;
    if (typeof ev.data === "string") {
      let msg: Record<string, unknown>;
      try {
        msg = JSON.parse(ev.data);
      } catch {
        return;
      }
      if (msg.type === "pong") {
        watched = true;
        armIdle();
        return;
      }
      armIdle();
      if (msg.type === "info") {
        o.onInfo?.({
          user: String(msg.user ?? ""),
          uid: Number(msg.uid ?? -1),
          shell: String(msg.shell ?? ""),
          cwd: String(msg.cwd ?? ""),
          host: msg.host ? String(msg.host) : undefined,
        });
      } else if (msg.type === "exit") {
        clearTimers();
        const cause = msg.cause as ProductMessage | undefined;
        o.onExit?.(Number(msg.code ?? 0), String(msg.reason ?? ""), cause && typeof cause.code === "string" ? cause : undefined);
      } else if (msg.type === "error") {
        clearTimers();
        o.onError?.(String(msg.message ?? "Terminal error"));
      }
      return;
    }
    armIdle();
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
    close() {
      clearTimers();
      if (ws.readyState === WS_OPEN || ws.readyState === WS_CONNECTING) {
        ws.close();
      }
    },
    get connected() {
      return open && !closeNotified && ws.readyState === WS_OPEN;
    },
  };
}

// TerminalSettings mirrors store.TerminalSettings. Reading and writing it goes
// through the shared api.settings() / api.putSetting() helpers rather than a
// second fetch wrapper here.
export interface TerminalSettings {
  enabled: boolean;
  idle_timeout_min: number;
  grace_sec: number;
  max_per_node: number;
  max_global: number;
}

export const defaultTerminalSettings: TerminalSettings = {
  enabled: true,
  idle_timeout_min: 15,
  grace_sec: 6,
  max_per_node: 4,
  max_global: 32,
};
