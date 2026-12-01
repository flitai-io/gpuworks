import { useEffect, useRef, useState } from "react";
import { previewBenchmark } from "../../api/endpoints/custom";
import type { PreviewRequest, PreviewResponse } from "../../api/types";

export type PreviewState = { data: PreviewResponse | null; error: unknown; loading: boolean };

const DEBOUNCE_MS = 400;

/**
 * Debounced `POST /benchmarks/preview`. Keeps the previous answer while a new
 * one is in flight so the panel does not flicker while typing.
 */
export function usePreview(request: PreviewRequest | null, limit = 5): PreviewState {
  const [state, setState] = useState<PreviewState>({ data: null, error: null, loading: false });
  const latest = useRef(request);
  latest.current = request;
  const key = request ? JSON.stringify(request) : "";

  useEffect(() => {
    const req = latest.current;
    if (!req) {
      setState({ data: null, error: null, loading: false });
      return;
    }
    setState((s) => ({ ...s, loading: true }));
    const ctrl = new AbortController();
    const timer = setTimeout(() => {
      previewBenchmark({ ...req, limit }, { signal: ctrl.signal }).then(
        (data) => {
          if (!ctrl.signal.aborted) setState({ data, error: null, loading: false });
        },
        (error: unknown) => {
          if (!ctrl.signal.aborted) setState((s) => ({ data: s.data, error, loading: false }));
        },
      );
    }, DEBOUNCE_MS);
    return () => {
      clearTimeout(timer);
      ctrl.abort();
    };
  }, [key, limit]);

  return state;
}
