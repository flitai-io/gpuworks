import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { openLiveStream, type LiveStreamState } from "../../liveStream";
import { apiResponseError, apiErrorText } from "../../apiError";
import { CHANGE_STREAM_IDLE_MS, CHANGE_STREAM_KEEPALIVE_EVENT } from "../../events/keepalive";
import { Button } from "../../components/ui/button";
import { logSurfaceStyle } from "../../theme/terminalTheme";
import { ansiToSegments, decodeLogEvent, ReplayOverlap } from "../logStream";

const LOG_TAIL_LIMIT = 2000;
// The replay arrives as one burst; this long without a line ends it.
const REPLAY_QUIET_MS = 300;

/** The container's live log. */
export default function ContainerLogs({ id }: { id: string }) {
  const { t } = useTranslation("computeContainers");
  const { t: tCommon } = useTranslation("common");
  const [lines, setLines] = useState<{ key: number; text: string }[]>([]);
  const [state, setState] = useState<LiveStreamState>("open");
  const [reason, setReason] = useState("");
  const [attempt, setAttempt] = useState(0);
  const linesRef = useRef(lines);
  linesRef.current = lines;
  const next = useRef(0);
  const pre = useRef<HTMLPreElement>(null);

  useEffect(() => {
    let overlap: ReplayOverlap | null = null;
    let quiet: number | undefined;
    const append = (texts: string[]) => {
      if (!texts.length) return;
      const added = texts.map((text) => ({ key: next.current++, text }));
      setLines((previous) => [...previous, ...added].slice(-LOG_TAIL_LIMIT));
    };
    const endReplay = () => {
      window.clearTimeout(quiet);
      if (overlap) append(overlap.flush());
      overlap = null;
    };
    const stream = openLiveStream({
      url: `/api/v1/compute-containers/${encodeURIComponent(id)}/logs`,
      keepalive: { event: CHANGE_STREAM_KEEPALIVE_EVENT, idleMs: CHANGE_STREAM_IDLE_MS },
      endEvent: "end",
      // Every open replays the last lines; compare them with what is shown.
      onOpen: () => { endReplay(); overlap = new ReplayOverlap(linesRef.current.map((line) => line.text)); },
      onEvent: (event, data) => {
        if (event === CHANGE_STREAM_KEEPALIVE_EVENT) return;
        const text = decodeLogEvent(data);
        if (!overlap?.comparing) { append([text]); return; }
        append(overlap.push(text));
        window.clearTimeout(quiet);
        quiet = overlap.comparing ? window.setTimeout(endReplay, REPLAY_QUIET_MS) : undefined;
      },
      onState: (nextState, refusal) => {
        setState(nextState);
        setReason("");
        if (refusal && nextState === "failed") void apiResponseError(refusal, "").then((error) => setReason(apiErrorText(tCommon, error)));
        else if (refusal) void apiResponseError(refusal, "");
      },
    });
    return () => { window.clearTimeout(quiet); stream.close(); };
  }, [id, attempt, tCommon]);

  useLayoutEffect(() => {
    if (pre.current) pre.current.scrollTop = pre.current.scrollHeight;
  }, [lines]);

  return (
    <div className="flex flex-col gap-2">
      {state !== "open" && (
        <div role="status" className="flex flex-wrap items-center gap-2 text-fg-muted">
          <span>{reason || t(state === "failed" ? "logs.failed" : state === "ended" ? "logs.ended" : "logs.retrying")}</span>
          {state !== "retrying" && <Button variant="ghost" size="sm" onClick={() => setAttempt((n) => n + 1)}>{t("logs.retry")}</Button>}
        </div>
      )}
      <pre ref={pre} aria-label={t("drawer.logs")} className="m-0 h-[60vh] overflow-auto rounded-md p-3" style={logSurfaceStyle}>
        {lines.length === 0 ? t("logs.waiting") : lines.map((line) => (
          <div key={line.key}>{ansiToSegments(line.text).map((segment, index) => <span key={index} style={segment.style}>{segment.text}</span>)}</div>
        ))}
      </pre>
    </div>
  );
}
