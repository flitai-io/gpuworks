import { useCallback, useEffect, useRef, useState } from "react";
import { APIError } from "../../../apiError";
import { appJobsApi, JOB_RUN_PAGE, type AppJobRun } from "../../../appJobsApi";
import { runEnded } from "./jobRunDisplay";

/** The first wait between reads while a run has not ended. */
export const RUNS_POLL_MS = 3000;
/** The longest wait: an unchanged list is read less and less often, up to this many times the first wait. */
export const RUNS_POLL_MAX_FACTOR = 8;

/** The runs of the newest page that replace their older copies, the older pages kept after them. */
function merge(head: AppJobRun[], loaded: AppJobRun[]): AppJobRun[] {
  const fresh = new Set(head.map((run) => run.id));
  const oldest = head.length > 0 ? head[head.length - 1].created_at : "";
  // A run that was on the first page and is gone from it was deleted, unless the page moved past it.
  return [...head, ...loaded.filter((run) => !fresh.has(run.id) && (head.length < JOB_RUN_PAGE ? false : run.created_at <= oldest))];
}

/** One page of an instance's runs and where the page after it starts ("" for none). */
interface RunsPage {
  items: AppJobRun[];
  next: string;
}

/**
 * Reads a page of the instance's runs from the cluster-wide list. A server
 * that has no such route answers 404 (legacy): its per-instance route is
 * read instead, whose next page starts after the last run of this one.
 */
async function readPage(instanceID: string, legacy: boolean, from: string): Promise<{ page: RunsPage; legacy: boolean }> {
  if (!legacy) {
    try {
      const page = await appJobsApi.list({ instance: [instanceID], limit: JOB_RUN_PAGE, cursor: from });
      return { page: { items: page.items, next: page.next ?? "" }, legacy: false };
    } catch (cause) {
      if (!(cause instanceof APIError && cause.status === 404)) throw cause;
    }
  }
  const page = await appJobsApi.runs(instanceID, { before: from || undefined });
  const last = page.items[page.items.length - 1];
  return { page: { items: page.items, next: page.items.length >= JOB_RUN_PAGE && last ? last.id : "" }, legacy: true };
}

/**
 * useJobRuns reads an instance's runs, newest first, a page at a time
 * (loadMore asks for the page after the oldest one shown). While any run
 * shown has not ended, the newest page is read again: after RUNS_POLL_MS,
 * then twice as long each time nothing changed, up to RUNS_POLL_MAX_FACTOR
 * times as long; a change, or refresh(), starts again from the shortest
 * wait. Once every run has ended there is no more polling. A hidden page
 * waits until it is shown.
 */
export function useJobRuns(instanceID: string, pollMs = RUNS_POLL_MS) {
  const [runs, setRuns] = useState<AppJobRun[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const [more, setMore] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const runsRef = useRef<AppJobRun[]>([]);
  const loadedRef = useRef(false);
  const legacy = useRef(false);
  const next = useRef("");
  const factor = useRef(1);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const alive = useRef(true);
  const generation = useRef(0);

  const schedule = useCallback((read: () => void) => {
    clearTimeout(timer.current);
    if (!runsRef.current.some((run) => !runEnded(run))) return;
    timer.current = setTimeout(() => {
      if (typeof document !== "undefined" && document.hidden) {
        const shown = () => { document.removeEventListener("visibilitychange", shown); read(); };
        document.addEventListener("visibilitychange", shown);
        return;
      }
      read();
    }, pollMs * factor.current);
  }, [pollMs]);

  const readHead = useCallback(async () => {
    const mine = generation.current;
    try {
      const { page, legacy: old } = await readPage(instanceID, legacy.current, "");
      if (!alive.current || mine !== generation.current) return;
      legacy.current = old;
      const merged = merge(page.items, runsRef.current);
      const changed = JSON.stringify(merged) !== JSON.stringify(runsRef.current);
      factor.current = changed ? 1 : Math.min(factor.current * 2, RUNS_POLL_MAX_FACTOR);
      runsRef.current = merged;
      setRuns(merged);
      setError(null);
      if (!loadedRef.current) {
        next.current = page.next;
        setMore(page.next !== "");
      }
      loadedRef.current = true;
      setLoaded(true);
    } catch (cause) {
      if (!alive.current || mine !== generation.current) return;
      setError(cause as Error);
      setLoaded(true);
      factor.current = Math.min(factor.current * 2, RUNS_POLL_MAX_FACTOR);
    }
    schedule(() => void readHead());
  }, [instanceID, schedule]);

  useEffect(() => {
    alive.current = true;
    generation.current++;
    runsRef.current = [];
    loadedRef.current = false;
    legacy.current = false;
    next.current = "";
    factor.current = 1;
    setRuns([]);
    setLoaded(false);
    setError(null);
    setMore(false);
    void readHead();
    return () => {
      alive.current = false;
      clearTimeout(timer.current);
    };
  }, [readHead]);

  /** Reads the newest page now and polls from the shortest wait again. */
  const refresh = useCallback(() => {
    factor.current = 1;
    clearTimeout(timer.current);
    return readHead();
  }, [readHead]);

  /** Reads the page after the oldest run shown. */
  const loadMore = useCallback(async () => {
    if (!next.current) return;
    setLoadingMore(true);
    try {
      const { page } = await readPage(instanceID, legacy.current, next.current);
      if (!alive.current) return;
      const known = new Set(runsRef.current.map((run) => run.id));
      runsRef.current = [...runsRef.current, ...page.items.filter((run) => !known.has(run.id))];
      next.current = page.next;
      setRuns(runsRef.current);
      setMore(page.next !== "");
      setError(null);
      schedule(() => void readHead());
    } catch (cause) {
      if (alive.current) setError(cause as Error);
    } finally {
      if (alive.current) setLoadingMore(false);
    }
  }, [instanceID, readHead, schedule]);

  return { runs, loaded, error, more, loadingMore, refresh, loadMore };
}
