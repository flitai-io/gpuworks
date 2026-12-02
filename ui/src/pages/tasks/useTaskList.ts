import { useCallback, useEffect, useRef, useState } from "react";
import { tasksApi, type Task, type TaskKind, type TaskQuery } from "../../tasksApi";

/** How many tasks one request asks for; "Load more" asks the next page of this size. */
export const TASK_PAGE_SIZE = 50;
export const TASK_POLL_BASE_MS = 3000;
export const TASK_POLL_MAX_MS = 30000;

/** Starts a timer and returns what stops it; tests inject their own so no test waits on a clock. */
export type Schedule = (run: () => void, ms: number) => () => void;

const timerSchedule: Schedule = (run, ms) => {
  const id = setTimeout(run, ms);
  return () => clearTimeout(id);
};

interface Snapshot {
  items: Task[];
  next: string;
  kinds: TaskKind[];
  unavailable: string[];
  /** How many pages the items hold, so a refresh reads as many. */
  pages: number;
}

export interface TaskListState {
  items: Task[];
  next: string;
  kinds: TaskKind[];
  unavailable: string[];
  /** Nothing has answered yet for the current filters. */
  loading: boolean;
  loadingMore: boolean;
  /** The first request failed: there is nothing to show. */
  error: Error | null;
  /** A later refresh failed: what is shown is older than it looks. */
  staleError: Error | null;
  updatedAt: Date | null;
  /** Whether the list is still being refreshed on its own. */
  polling: boolean;
  /** Read again now, as the user asked. */
  reload: () => void;
  loadMore: () => void;
  /** Starts the refresh cadence again from its fastest, after something the user did. */
  touch: () => void;
}

/**
 * useTaskList reads the first page of the task list for a query, appends the
 * next page on request, and keeps what is shown fresh while any shown task is
 * not ended: it asks again after base ms, then after twice that, up to max,
 * and starts over when the user does something. When every shown task has
 * ended nothing is asked again, since an ended task does not change.
 */
export function useTaskList(query: Omit<TaskQuery, "cursor" | "limit">, { baseMs = TASK_POLL_BASE_MS, maxMs = TASK_POLL_MAX_MS, schedule = timerSchedule }: { baseMs?: number; maxMs?: number; schedule?: Schedule } = {}): TaskListState {
  const queryKey = JSON.stringify(query);
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [error, setError] = useState<Error | null>(null);
  const [staleError, setStaleError] = useState<Error | null>(null);
  const [updatedAt, setUpdatedAt] = useState<Date | null>(null);
  const [loadingMore, setLoadingMore] = useState(false);
  // epoch restarts the timer; attempt is how many refreshes have run since the user last acted.
  const [clock, setClock] = useState({ epoch: 0, attempt: 0 });
  const generation = useRef(0);
  const inFlight = useRef(false);
  const latest = useRef({ query, snapshot });
  latest.current = { query, snapshot };

  const fetchFirst = useCallback(async (pages: number, gen: number, signal?: AbortSignal): Promise<Snapshot> => {
    const base = latest.current.query;
    let first = await tasksApi.list({ ...base, limit: TASK_PAGE_SIZE }, signal);
    let items = first.items;
    let next = first.next;
    let read = 1;
    // A refresh reads as many pages as are shown, so a task further down still updates.
    while (read < pages && next && gen === generation.current) {
      const page = await tasksApi.list({ ...base, limit: TASK_PAGE_SIZE, cursor: next }, signal);
      items = [...items, ...page.items];
      next = page.next;
      read += 1;
      first = { ...first, unavailable: [...new Set([...first.unavailable, ...page.unavailable])] };
    }
    return { items, next, kinds: first.kinds, unavailable: first.unavailable, pages: read };
  }, []);

  // A new query starts over: the old answer belongs to other filters.
  useEffect(() => {
    const gen = ++generation.current;
    const controller = new AbortController();
    setSnapshot(null);
    setError(null);
    setStaleError(null);
    setClock((current) => ({ epoch: current.epoch + 1, attempt: 0 }));
    fetchFirst(1, gen, controller.signal).then(
      (next) => { if (gen === generation.current) { setSnapshot(next); setUpdatedAt(new Date()); } },
      (cause: unknown) => { if (gen === generation.current && !controller.signal.aborted) setError(cause instanceof Error ? cause : new Error(String(cause))); },
    );
    return () => controller.abort();
  }, [queryKey, fetchFirst]);

  const refresh = useCallback(async (foreground: boolean) => {
    if (inFlight.current) return;
    const gen = generation.current;
    inFlight.current = true;
    try {
      const next = await fetchFirst(latest.current.snapshot?.pages ?? 1, gen);
      if (gen !== generation.current) return;
      setSnapshot(next);
      setError(null);
      setStaleError(null);
      setUpdatedAt(new Date());
    } catch (cause) {
      if (gen !== generation.current) return;
      const failure = cause instanceof Error ? cause : new Error(String(cause));
      if (latest.current.snapshot) setStaleError(failure); else if (foreground) setError(failure);
    } finally {
      inFlight.current = false;
    }
  }, [fetchFirst]);

  const touch = useCallback(() => setClock((current) => ({ epoch: current.epoch + 1, attempt: 0 })), []);
  const reload = useCallback(() => { touch(); void refresh(true); }, [refresh, touch]);

  const loadMore = useCallback(() => {
    const current = latest.current.snapshot;
    if (!current?.next) return;
    const gen = generation.current;
    touch();
    setLoadingMore(true);
    tasksApi.list({ ...latest.current.query, limit: TASK_PAGE_SIZE, cursor: current.next }).then(
      (page) => {
        if (gen !== generation.current) return;
        setSnapshot((now) => {
          if (!now) return now;
          const known = new Set(now.items.map((task) => task.kind + "/" + task.id));
          const added = page.items.filter((task) => !known.has(task.kind + "/" + task.id));
          return { ...now, items: [...now.items, ...added], next: page.next, pages: now.pages + 1, unavailable: [...new Set([...now.unavailable, ...page.unavailable])] };
        });
        setStaleError(null);
      },
      (cause: unknown) => { if (gen === generation.current) setStaleError(cause instanceof Error ? cause : new Error(String(cause))); },
    ).finally(() => setLoadingMore(false));
  }, [touch]);

  const polling = !!snapshot && snapshot.items.some((task) => task.phase !== "ended");
  useEffect(() => {
    if (!polling) return;
    const delay = Math.min(maxMs, baseMs * 2 ** clock.attempt);
    return schedule(() => {
      // A hidden tab does not ask; it asks as soon as it is shown again (below).
      if (!document.hidden) void refresh(false);
      setClock((current) => ({ ...current, attempt: current.attempt + 1 }));
    }, delay);
  }, [polling, clock, baseMs, maxMs, schedule, refresh]);

  useEffect(() => {
    if (!polling) return;
    const onVisible = () => { if (!document.hidden) void refresh(false); };
    document.addEventListener("visibilitychange", onVisible);
    return () => document.removeEventListener("visibilitychange", onVisible);
  }, [polling, refresh]);

  return {
    items: snapshot?.items ?? [],
    next: snapshot?.next ?? "",
    kinds: snapshot?.kinds ?? [],
    unavailable: snapshot?.unavailable ?? [],
    loading: !snapshot && !error,
    loadingMore,
    error: snapshot ? null : error,
    staleError,
    updatedAt,
    polling,
    reload,
    loadMore,
    touch,
  };
}
