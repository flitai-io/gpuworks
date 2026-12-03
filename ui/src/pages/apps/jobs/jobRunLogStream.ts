// Reading a job run's container logs (GET /app-job-runs/{id}/logs): an SSE
// answer of one "data:" line per log line, which ends when the container
// exits, at once with the log the node kept once the job ended (it removes
// the container), or at once when there is neither. It is read with fetch and
// not EventSource, which would reconnect on its own after every end and
// replay the last lines each time; here an end is an end, and reconnecting
// is the reader's choice.
import { localizedResponseError } from "../../../api";
import { APIError } from "../../../apiError";
import { decodeLogEvent } from "../../logStream";

/**
 * How a stream finished: it ended (the container exited, or the kept log
 * was read to its end), the server said there are no logs (APP_JOB_LOGS_NONE:
 * no container on the node and no kept log - one was never created), or it
 * failed.
 */
export type LogStreamEnd = { kind: "ended"; lines: number } | { kind: "none" } | { kind: "failed"; error: Error } | { kind: "aborted" };

/** The server's answers for logs that do not exist (a job run's rank without container or kept log, an app instance without container). */
export const LOGS_NONE: readonly string[] = ["APP_JOB_LOGS_NONE", "APP_INSTANCE_LOGS_NONE"];

/**
 * SSEDecoder turns the bytes of an SSE answer into its events' data, one
 * string per event (its data lines joined with "\n"). A partial line waits
 * for the rest of it.
 */
export class SSEDecoder {
  private buffer = "";
  private data: string[] = [];
  private readonly text = new TextDecoder();

  push(chunk: Uint8Array): string[] {
    this.buffer += this.text.decode(chunk, { stream: true });
    return this.drain();
  }

  /** The events a stream that ended mid-event still holds. */
  end(): string[] {
    this.buffer += this.text.decode();
    const out = this.drain();
    if (this.buffer) {
      this.line(this.buffer);
      this.buffer = "";
    }
    if (this.data.length) {
      out.push(this.data.join("\n"));
      this.data = [];
    }
    return out;
  }

  private drain(): string[] {
    const out: string[] = [];
    let at: number;
    while ((at = this.buffer.indexOf("\n")) >= 0) {
      const raw = this.buffer.slice(0, at).replace(/\r$/, "");
      this.buffer = this.buffer.slice(at + 1);
      if (raw === "") {
        if (this.data.length) out.push(this.data.join("\n"));
        this.data = [];
      } else {
        this.line(raw);
      }
    }
    return out;
  }

  private line(raw: string) {
    if (raw.startsWith(":")) return; // a comment (keep-alive)
    const colon = raw.indexOf(":");
    const field = colon < 0 ? raw : raw.slice(0, colon);
    if (field !== "data") return;
    let value = colon < 0 ? "" : raw.slice(colon + 1);
    if (value.startsWith(" ")) value = value.slice(1);
    this.data.push(value);
  }
}

/**
 * streamRunLogs reads the logs at path, calling onLine for each line, until
 * the answer ends, fails or signal aborts. It never throws.
 */
export async function streamRunLogs(path: string, onLine: (line: string) => void, signal: AbortSignal): Promise<LogStreamEnd> {
  let lines = 0;
  try {
    const res = await fetch(path, { credentials: "include", headers: { Accept: "text/event-stream" }, signal });
    if (!res.ok) {
      const error = await localizedResponseError(res, `${path}: ${res.status}`);
      if (error instanceof APIError && LOGS_NONE.includes(error.code)) return { kind: "none" };
      return { kind: "failed", error };
    }
    if (!res.body) return { kind: "ended", lines };
    const reader = res.body.getReader();
    const decoder = new SSEDecoder();
    for (;;) {
      const { done, value } = await reader.read();
      const events = done ? decoder.end() : decoder.push(value);
      for (const event of events) {
        lines++;
        onLine(decodeLogEvent(event));
      }
      if (done) return { kind: "ended", lines };
    }
  } catch (error) {
    if (signal.aborted) return { kind: "aborted" };
    return { kind: "failed", error: error instanceof Error ? error : new Error(String(error)) };
  }
}
