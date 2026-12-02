import { useCallback, useEffect, useRef, useState } from "react";
import { appJobsApi, JOB_RUN_PAGE, type AppJobRun, type AppJobRunGroup } from "../../../appJobsApi";

/** The most runs one read asks for (the server's limit). */
const MAX_PAGE = 200;

/**
 * useJobRunGroup reads one run group of an instance: its summary (how many
 * runs, how many have not ended, how many in each state, all the server's
 * counts) and, once open, its runs newest first, a page at a time (loadMore
 * asks for the page after the last shown). Both are read again when token
 * changes (the list the group is shown in was read again) and every pollMs
 * while the group has runs that have not ended. A failing read keeps what was
 * read before and says why in summaryError or runsError.
 */
export function useJobRunGroup(instanceID: string, group: string, open: boolean, token: number, pollMs: number) {
  const [summary, setSummary] = useState<AppJobRunGroup>();
  const [summaryError, setSummaryError] = useState<Error>();
  const [runs, setRuns] = useState<AppJobRun[]>([]);
  const [runsLoaded, setRunsLoaded] = useState(false);
  const [runsError, setRunsError] = useState<Error>();
  const [more, setMore] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const size = useRef(JOB_RUN_PAGE);
  const alive = useRef(true);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const generation = useRef(0);
  const openRef = useRef(open);
  openRef.current = open;

  const read = useCallback(async () => {
    const mine = generation.current;
    clearTimeout(timer.current);
    let active = 0;
    try {
      const next = await appJobsApi.group(instanceID, group);
      if (!alive.current || mine !== generation.current) return;
      setSummary(next);
      setSummaryError(undefined);
      active = next.active;
    } catch (cause) {
      if (!alive.current || mine !== generation.current) return;
      setSummaryError(cause as Error);
    }
    if (openRef.current) {
      const limit = Math.min(MAX_PAGE, size.current);
      try {
        const page = await appJobsApi.runs(instanceID, { group, limit });
        if (!alive.current || mine !== generation.current) return;
        setRuns(page.items);
        setMore(page.items.length >= limit);
        setRunsError(undefined);
        setRunsLoaded(true);
      } catch (cause) {
        if (!alive.current || mine !== generation.current) return;
        setRunsError(cause as Error);
        setRunsLoaded(true);
      }
    }
    if (active > 0) timer.current = setTimeout(() => void read(), pollMs);
  }, [instanceID, group, pollMs]);

  useEffect(() => {
    alive.current = true;
    generation.current++;
    void read();
    return () => {
      alive.current = false;
      clearTimeout(timer.current);
    };
  // token: the list this group is shown in was read again; open: its runs are asked for now.
  }, [read, token, open]);

  const loadMore = useCallback(async () => {
    const last = runs[runs.length - 1];
    if (!last) return;
    setLoadingMore(true);
    try {
      const page = await appJobsApi.runs(instanceID, { group, limit: JOB_RUN_PAGE, before: last.id });
      if (!alive.current) return;
      const known = new Set(runs.map((run) => run.id));
      size.current = runs.length + page.items.length;
      setRuns([...runs, ...page.items.filter((run) => !known.has(run.id))]);
      setMore(page.items.length >= JOB_RUN_PAGE);
      setRunsError(undefined);
    } catch (cause) {
      if (alive.current) setRunsError(cause as Error);
    } finally {
      if (alive.current) setLoadingMore(false);
    }
  }, [instanceID, group, runs]);

  return { summary, summaryError, runs, runsLoaded, runsError, more, loadingMore, loadMore, refresh: read };
}
