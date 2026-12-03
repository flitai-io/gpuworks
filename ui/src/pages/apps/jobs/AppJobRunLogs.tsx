import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../../components/ui/button";
import { Notice } from "../../../ui-kit/Notice";
import { message } from "../../../ui-kit/feedback";
import { appJobsApi, type AppJobRun } from "../../../appJobsApi";
import { copyText } from "../../../clipboard";
import { appErrorText } from "../appDisplay";
import { streamRunLogs } from "./jobRunLogStream";

/** How many lines the viewer keeps; older ones are dropped as new ones arrive. */
export const LOG_BUFFER_LINES = 5000;

// How often lines that arrived are shown.
const FLUSH_MS = 50;

type Phase = "waiting" | "connecting" | "streaming" | "ended" | "failed";

/**
 * AppJobRunLogs shows a run's container logs as they come: the last lines,
 * then what follows until the container exits. The view follows the newest
 * line until scrolling is paused (the stream goes on); reconnect reads it
 * again from the last lines; copy takes what is shown. At most LOG_BUFFER_LINES lines are
 * kept. Until the run starts there is no container: the stream is opened
 * once the server says the run started (or ended), not before. After the
 * job exits the node keeps the end of its log and removes the container; the
 * same route then serves that kept log, so an ended run reads it again and
 * says the lines are the kept ones. When the server has neither a container
 * nor a kept log (APP_JOB_LOGS_NONE: the run never started one) there are
 * no logs, which is not an error.
 */
export default function AppJobRunLogs({ run, rank, tall, bufferLines = LOG_BUFFER_LINES }: {
  run: Pick<AppJobRun, "id" | "started_at" | "finished_at">;
  /** The rank of a run over several nodes whose logs are read; undefined reads the server's default (rank 0). */
  rank?: number;
  /** A viewer that takes most of the window's height. */
  tall?: boolean;
  bufferLines?: number;
}) {
  const { t } = useTranslation("appJobs");
  // No container before the run starts: nothing to read yet.
  const waiting = run.started_at === null && run.finished_at === null;
  // Once the run ended its log is read again: the node now serves what it kept.
  const ended = run.finished_at !== null;
  return <ContainerLogs path={appJobsApi.logsPath(run.id, rank)} waiting={waiting} streamKey={ended ? "kept" : "live"} tall={tall} bufferLines={bufferLines}
    gone={t("logs.none")} ended={ended ? t("logs.kept") : undefined} />;
}

/**
 * ContainerLogs is the log viewer of a container the server streams over
 * SSE at path (a job run's rank, an app instance): see AppJobRunLogs. While
 * waiting nothing is read; a change of streamKey reads the stream again (the
 * container it names may have been replaced). notStarted, gone and ended
 * override the words for "no container yet", "no logs" and a log that ended
 * with lines.
 */
export function ContainerLogs({ path, waiting = false, tall = false, streamKey = "", notStarted, gone, ended, bufferLines = LOG_BUFFER_LINES }: {
  path: string;
  waiting?: boolean;
  tall?: boolean;
  streamKey?: string;
  notStarted?: string;
  gone?: string;
  ended?: string;
  bufferLines?: number;
}) {
  const { t } = useTranslation("appJobs");
  const { t: tCommon } = useTranslation("common");
  const [lines, setLines] = useState<string[]>([]);
  const [dropped, setDropped] = useState(0);
  const [phase, setPhase] = useState<Phase>("connecting");
  const [received, setReceived] = useState(0);
  const [error, setError] = useState<string>();
  const [follow, setFollow] = useState(true);
  const [attempt, setAttempt] = useState(0);
  const pre = useRef<HTMLPreElement>(null);

  useEffect(() => {
    const controller = new AbortController();
    setLines([]);
    setDropped(0);
    setReceived(0);
    setError(undefined);
    if (waiting) {
      setPhase("waiting");
      return;
    }
    setPhase("connecting");
    // Lines are gathered here and shown at most every FLUSH_MS, so a fast
    // stream does not render once per line.
    const buffer: string[] = [];
    let disposed = false;
    let count = 0;
    let lost = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const flush = () => {
      timer = undefined;
      setLines(buffer.slice());
      setReceived(count);
      setDropped(lost);
    };
    const onLine = (line: string) => {
      count++;
      buffer.push(line);
      if (buffer.length > bufferLines) {
        lost += buffer.length - bufferLines;
        buffer.splice(0, buffer.length - bufferLines);
      }
      setPhase("streaming");
      timer ??= setTimeout(flush, FLUSH_MS);
    };
    void streamRunLogs(path, onLine, controller.signal).then((end) => {
      if (disposed) return;
      if (timer !== undefined) {
        clearTimeout(timer);
        flush();
      }
      if (end.kind === "aborted") return;
      // No container on the node: the same "no logs" as a stream that ends
      // without a line.
      if (end.kind === "none") {
        setPhase("ended");
        return;
      }
      if (end.kind === "failed") {
        setError(appErrorText(tCommon, end.error));
        setPhase("failed");
        return;
      }
      setPhase("ended");
    });
    return () => {
      disposed = true;
      if (timer !== undefined) clearTimeout(timer);
      controller.abort();
    };
  }, [path, waiting, streamKey, attempt, bufferLines, tCommon]);

  useEffect(() => {
    if (follow && pre.current) pre.current.scrollTop = pre.current.scrollHeight;
  }, [lines, follow]);

  const copy = async () => {
    if (await copyText(lines.join("\n"))) message.success(t("logs.copied"));
    else message.error(t("logs.copyFailed"));
  };

  let state: string;
  if (phase === "waiting") state = notStarted ?? t("logs.notStarted");
  else if (phase === "connecting") state = t("logs.connecting");
  else if (phase === "streaming") state = t("logs.streaming");
  else if (phase === "failed") state = t("logs.failed");
  else if (received > 0) state = ended ?? t("logs.ended");
  else state = gone ?? t("logs.gone");

  const live = phase === "connecting" || phase === "streaming";
  return (
    <section aria-label={t("logs.title")} className="flex min-h-0 flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <span role="status" className="text-label text-fg-muted">{state}</span>
        <span className="ml-auto flex flex-wrap gap-1">
          {/* Pausing only stops the view from following the newest line; the stream goes on. */}
          <Button variant="ghost" size="sm" aria-pressed={!follow} onClick={() => setFollow((on) => !on)}>{follow ? t("logs.pause") : t("logs.resume")}</Button>
          {phase !== "waiting" && !live && <Button variant="ghost" size="sm" onClick={() => setAttempt((n) => n + 1)}>{t("logs.reconnect")}</Button>}
          <Button variant="ghost" size="sm" disabled={lines.length === 0} onClick={() => void copy()}>{t("logs.copy")}</Button>
        </span>
      </div>
      {phase === "failed" && error && <Notice tone="danger" role="alert" title={t("logs.failed")}>{error}</Notice>}
      {dropped > 0 && <span className="text-label text-fg-muted">{t("logs.truncated", { count: bufferLines })}</span>}
      <pre ref={pre} aria-label={t("logs.lines")} tabIndex={0}
        className={`${tall ? "h-[60dvh] min-h-64" : "max-h-96 min-h-24"} overflow-auto rounded-lg bg-surface-sunken p-3 font-mono text-label leading-5 whitespace-pre-wrap break-all`}>
        {lines.join("\n")}
      </pre>
    </section>
  );
}
