import { useEffect, useRef, useState } from "react";
import { terminalOptions } from "../theme/terminalTheme";
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";
import {
  openTerminalSocket,
  terminalPreflight,
  type TerminalGuardChallenge,
  type TerminalInfo,
  type TerminalSocket,
  type TerminalTarget,
} from "../terminal";
import { requestStepUp } from "../stepUp";
import TerminalGuardDialog from "./TerminalGuardDialog";
import { useTranslation } from "react-i18next";
import { apiErrorText, productMessageText } from "../apiError";
import { terminalPreflightReason } from "../terminalMessages";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { Notice } from "../ui-kit/Notice";

// This module is loaded lazily so xterm (~250 KB) stays out of the main bundle;
// only operators who actually open a terminal download it.

/** A terminal other than a node's: where its socket is and how to ask whether it may open. */
export interface TerminalEndpoint {
  path: string;
  /** What kind of terminal the bar names. */
  title: string;
  /** Rejects with the server's refusal. */
  check: () => Promise<void>;
}

interface Props {
  nodeUUID?: string;
  hostname?: string;
  target?: TerminalTarget;
  ref_?: string; // container id for the container target
  /** Set instead of nodeUUID; it must keep its identity while the session is to stay open. */
  endpoint?: TerminalEndpoint;
}

type Status =
  | { kind: "connecting" }
  | { kind: "open" }
  // cause: why a session the shell did not end was ended (stated on the page)
  | { kind: "exited"; code: number; reason: string; cause?: string }
  | { kind: "error"; message: string };

export default function NodeTerminal({ nodeUUID = "", hostname, target = "host", ref_, endpoint }: Props) {
  const { t } = useTranslation("nodes");
  const { t: tCommon } = useTranslation("common");
  const holder = useRef<HTMLDivElement | null>(null);
  const termRef = useRef<Terminal | null>(null);
  const sockRef = useRef<TerminalSocket | null>(null);
  const [status, setStatus] = useState<Status>({ kind: "connecting" });
  const [info, setInfo] = useState<TerminalInfo | null>(null);
  const [containerRuntime, setContainerRuntime] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [guardChallenge, setGuardChallenge] = useState<TerminalGuardChallenge | null>(null);
  const [guardError, setGuardError] = useState("");
  const [guardSubmitting, setGuardSubmitting] = useState(false);
  const [guardNotice, setGuardNotice] = useState("");

  useEffect(() => {
    const node = holder.current;
    if (!node) return;

    let disposed = false;
    let ended = false;
    const term = new Terminal({
      cursorBlink: false,
      disableStdin: true,
      ...terminalOptions,
      scrollback: 5000,
      // Matches the TERM=xterm-256color the agent exports.
      allowProposedApi: true,

    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(node);
    fit.fit();
    termRef.current = term;

    const lockInput = () => {
      term.options.disableStdin = true;
      term.options.cursorBlink = false;
    };

    let sock: TerminalSocket | null = null;

    // The preflight runs first because a browser cannot read the HTTP status of a
    // failed WebSocket handshake: without it "disabled by an admin", "node
    // offline", "agent too old" and "session limit reached" would all look like
    // an unexplained connection failure.
    (async () => {
      try {
        const pre = endpoint ? await endpoint.check() : await terminalPreflight(nodeUUID);
        if (disposed) return;
        setContainerRuntime(target === "container" ? (pre?.container_runtime ?? "") : "");
        if (pre && !pre.can_open) {
          ended = true;
          lockInput();
          const msg = pre.reason_code
            ? productMessageText(tCommon, { code: pre.reason_code, params: { target, max_mode: pre.max_mode ?? "off", retry_after: pre.retry_after, client_ip: pre.client_ip }, message: pre.reason })
            : (terminalPreflightReason(pre.reason, t) || t("terminalView.cannotOpen"));
          setStatus({ kind: "error", message: msg });
          return;
        }
        if (pre && target === "host" && pre.host_allowed === false) {
          ended = true;
          lockInput();
          const msg = pre.host_reason_code
            ? productMessageText(tCommon, { code: pre.host_reason_code, params: { target: "host", max_mode: pre.max_mode ?? "container", fix: pre.host_fix ?? "gpuworks-agent web-terminal --enable-host 30m", retry_after: pre.retry_after, client_ip: pre.client_ip }, message: pre.host_reason ?? "" })
            : (terminalPreflightReason(pre.host_reason ?? "", t) || t("terminalView.cannotOpen"));
          setStatus({ kind: "error", message: msg });
          return;
        }
        if (pre && target === "host" && pre.host_step_up_required) {
          if (pre.step_up_password_set === false) {
            ended = true;
            lockInput();
            setStatus({ kind: "error", message: productMessageText(tCommon, { code: "STEP_UP_PASSWORD_NOT_SET", params: { action: "host_terminal" }, message: "" }) });
            return;
          }
          if (pre.step_up_mfa_enrolled === false) {
            ended = true;
            lockInput();
            setStatus({ kind: "error", message: productMessageText(tCommon, { code: "STEP_UP_MFA_NOT_ENROLLED", params: { action: "host_terminal" }, message: "" }) });
            return;
          }
          const ok = await requestStepUp(pre.step_up_methods ?? ["password"]);
          if (disposed) return;
          if (!ok) {
            ended = true;
            lockInput();
            setStatus({ kind: "error", message: productMessageText(tCommon, { code: "STEP_UP_REQUIRED", params: { action: "host_terminal" }, message: "" }) });
            return;
          }
        }
        if (pre && target === "container" && (pre.container_allowed === false || !pre.container_supported)) {
          ended = true;
          lockInput();
          const msg = pre.container_reason_code
            ? productMessageText(tCommon, { code: pre.container_reason_code, params: { target: "container", max_mode: pre.max_mode ?? "off", fix: pre.container_fix ?? "gpuworks-agent web-terminal --enable-container 30m", client_ip: pre.client_ip }, message: pre.container_reason })
            : (terminalPreflightReason(pre.container_reason, t) || t("terminalView.containerUnsupported"));
          setStatus({ kind: "error", message: msg });
          return;
        }

        sock = openTerminalSocket({
          nodeUUID,
          path: endpoint?.path,
          target,
          ref: ref_,
          rows: term.rows,
          cols: term.cols,
          onOpen: () => {
            if (disposed || ended) return;
            term.options.disableStdin = false;
            term.options.cursorBlink = true;
            setStatus((s) => (s.kind === "connecting" ? { kind: "open" } : s));
            term.focus();
          },
          onData: (bytes) => {
            // Passing bytes (not a decoded string) lets xterm's own UTF-8 decoder
            // reassemble multi-byte characters split across frames, which is what
            // keeps Chinese output and nvidia-smi's box drawing intact.
            term.write(bytes);
          },
          onInfo: (i) => {
            if (!disposed) setInfo(i);
          },
          onExit: (code, reason, cause) => {
            if (disposed) return;
            ended = true;
            lockInput();
            setGuardChallenge(null);
            setGuardSubmitting(false);
            setStatus({ kind: "exited", code, reason, cause: cause ? productMessageText(tCommon, cause) : undefined });
            term.write(`\r\n\x1b[33m[${t("terminalView.sessionEnded")}] code=${code}${reason ? ` (${reason})` : ""}\x1b[0m\r\n`);
          },
          onError: (message) => {
            if (disposed) return;
            ended = true;
            lockInput();
            setGuardChallenge(null);
            setGuardSubmitting(false);
            setStatus({ kind: "error", message });
          },
          onGuardChallenge: (challenge) => {
            if (disposed || ended) return;
            term.options.disableStdin = true;
            setGuardError("");
            setGuardSubmitting(false);
            setGuardChallenge(challenge);
          },
          onGuardResolved: (resolution) => {
            if (disposed) return;
            setGuardSubmitting(false);
            if (resolution.status === "rejected") {
              setGuardError(resolution.error ? productMessageText(tCommon, resolution.error) : t("terminalView.guard.verifyFailed"));
              return;
            }
            setGuardChallenge(null);
            setGuardError("");
            if (!ended) {
              term.options.disableStdin = false;
              term.focus();
            }
          },
          onGuardNotice: (cause) => {
            if (disposed) return;
            setGuardNotice(productMessageText(tCommon, cause));
          },
          onClose: () => {
            if (disposed) return;
            lockInput();
            setGuardChallenge(null);
            setGuardSubmitting(false);
            if (ended) return;
            ended = true;
            // A close no exit message announced: the connection to the
            // control plane itself was lost (a member restart, the network).
            setStatus({ kind: "exited", code: -1, reason: t("terminalView.connectionClosed"), cause: t("terminalView.connectionLost") });
            term.write(`\r\n\x1b[33m[${t("terminalView.sessionEnded")}] ${t("terminalView.connectionClosed")}\x1b[0m\r\n`);
          },
        });
        sockRef.current = sock;
        term.onData((d) => {
          if (!ended) sock?.send(d);
        });
      } catch (err) {
        if (!disposed) {
          ended = true;
          lockInput();
          setStatus({ kind: "error", message: apiErrorText(tCommon, err) });
        }
      }
    })();

    // Refit on container resize and tell the agent, so full-screen programs
    // receive SIGWINCH and redraw at the new size.
    let raf = 0;
    const observer = new ResizeObserver(() => {
      cancelAnimationFrame(raf);
      raf = requestAnimationFrame(() => {
        try {
          fit.fit();
        } catch {
          return; // element not laid out yet
        }
        sockRef.current?.resize(term.rows, term.cols);
      });
    });
    observer.observe(node);

    return () => {
      disposed = true;
      observer.disconnect();
      cancelAnimationFrame(raf);
      // Closing the socket is what makes the server tear the pty down, which
      // reaps the whole terminal session on the node.
      sock?.close();
      sockRef.current = null;
      term.dispose();
      termRef.current = null;
    };
  }, [nodeUUID, target, ref_, endpoint, attempt, t, tCommon]);

  const label = hostname || nodeUUID;
  const closed = status.kind === "exited" || status.kind === "error";
  const reconnect = (
    <Button size="sm" variant="tertiary" leadingIcon={ConsoleIcon.refresh} onClick={() => { setInfo(null); setStatus({ kind: "connecting" }); setAttempt((n) => n + 1); }}>
      {t("terminalView.reconnect")}
    </Button>
  );

  return (
    <div className="node-terminal" style={{ background: terminalOptions.theme.background }}>
      <div className="node-terminal-bar">
        <span className="inline-flex flex-wrap items-center gap-2">
          <span className="font-semibold" style={{ color: terminalOptions.theme.foreground }}>
            {endpoint?.title ?? t(target === "container" ? "terminalView.container" : "terminalView.host")} · {label}
          </span>
          {status.kind === "connecting" && <Badge status="info">{t("terminalView.status.connecting")}</Badge>}
          {status.kind === "open" && <Badge status="success">{t("terminalView.status.open")}</Badge>}
          {status.kind === "exited" && <Badge status="neutral">{t("terminalView.status.exited")}</Badge>}
          {status.kind === "error" && <Badge status="danger">{t("terminalView.status.error")}</Badge>}
          {info && (
            // The agent runs as root under systemd but as the installing user via
            // the nohup fallback, so the real account is shown rather than assumed.
            <Badge color={info.uid === 0 ? "orange" : "blue"}>
              {info.user}
              {info.uid >= 0 ? ` (uid ${info.uid})` : ""}
            </Badge>
          )}
          {info?.shell && <span className="text-label text-fg-subtle">{info.shell}</span>}
        </span>
        {closed && !(status.kind === "exited" && status.cause) && reconnect}
      </div>

      {status.kind === "error" && (
        <Notice tone="danger" className="rounded-none" title={status.message} />
      )}
      {status.kind === "exited" && status.cause && (
        <Notice tone="warning" role="alert" className="rounded-none" title={status.cause} action={reconnect} />
      )}
      {target === "container" && containerRuntime === "udocker" && status.kind !== "error" && (
        <Notice tone="info" role="alert" className="rounded-none" title={t("terminalView.runveilShell")} />
      )}
      {guardNotice && status.kind === "open" && (
        <Notice
          tone="warning"
          role="alert"
          className="rounded-none"
          title={guardNotice}
          action={<Button size="sm" variant="tertiary" onClick={() => setGuardNotice("")}>{tCommon("actions.close")}</Button>}
        />
      )}

      <div className="node-terminal-surface" ref={holder} />
      <TerminalGuardDialog
        challenge={guardChallenge}
        error={guardError}
        submitting={guardSubmitting}
        onVerify={(id, creds) => {
          setGuardError("");
          setGuardSubmitting(true);
          sockRef.current?.verifyGuard(id, creds);
        }}
        onCancel={(id) => {
          setGuardSubmitting(true);
          sockRef.current?.cancelGuard(id);
        }}
      />
    </div>
  );
}
