import { useCallback, useEffect, useRef, useState } from "react";
import { APIError } from "../../../apiError";
import { appJobsApi, type AppJobRun } from "../../../appJobsApi";
import { runEnded } from "./jobRunDisplay";

/** How often a run that has not ended is read again. */
export const RUN_POLL_MS = 3000;

/**
 * useJobRun reads one run and, until it has ended, reads it again every
 * pollMs. A read that fails keeps the run last read (error says why it is
 * stale); notFound is the server's 404: the run does not exist (any more).
 */
export function useJobRun(id: string, pollMs = RUN_POLL_MS) {
  const [run, setRun] = useState<AppJobRun>();
  const [error, setError] = useState<Error>();
  const [loading, setLoading] = useState(true);
  const alive = useRef(true);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const generation = useRef(0);

  const read = useCallback(async () => {
    const mine = generation.current;
    clearTimeout(timer.current);
    try {
      const next = await appJobsApi.run(id);
      if (!alive.current || mine !== generation.current) return;
      setRun(next);
      setError(undefined);
      if (!runEnded(next)) timer.current = setTimeout(() => void read(), pollMs);
    } catch (cause) {
      if (!alive.current || mine !== generation.current) return;
      setError(cause as Error);
    } finally {
      if (alive.current && mine === generation.current) setLoading(false);
    }
  }, [id, pollMs]);

  useEffect(() => {
    alive.current = true;
    generation.current++;
    setRun(undefined);
    setError(undefined);
    setLoading(true);
    void read();
    return () => {
      alive.current = false;
      clearTimeout(timer.current);
    };
  }, [read]);

  return { run, error, loading, notFound: !run && error instanceof APIError && error.status === 404, refresh: read };
}
