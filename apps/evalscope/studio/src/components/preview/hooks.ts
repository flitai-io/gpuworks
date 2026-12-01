import { keepPreviousData, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useMemo, useState } from "react";
import {
  cancelPreviewJob,
  createPreview,
  getLengths,
  getPreview,
  listPreviewSamples,
  startLengths,
  type LengthsQuery,
  type PreviewSamplesQuery,
} from "../../api/endpoints/preview";
import type { LengthReport, LengthsRequest, PreviewJob, PreviewSet, StudioTaskSpec } from "../../api/types";
import { emptySpec } from "../../utils/spec";

export const PREVIEW_POLL_MS = 1000;

const jobBusy = (j: PreviewJob | null | undefined) => !!j && (j.state === "queued" || j.state === "running");
export const setBusy = (s: PreviewSet | undefined) => !!s && (s.state === "rendering" || jobBusy(s.job));

/** Only what decides the questions and their lengths (name and judge changes do not re-create the set). */
function specKey(spec: StudioTaskSpec): string {
  const { benchmarks, params, task_config_overrides, model, scoring } = spec;
  return JSON.stringify({
    model,
    benchmarks,
    overrides: task_config_overrides,
    per_benchmark: scoring.per_benchmark,
    limit: params.limit,
    seed: params.seed,
    max_tokens: params.max_tokens,
    disable_thinking: params.disable_thinking,
    extra: params.generation_extra,
  });
}

/** A spec that previews just these benchmarks (all questions, no model). */
export function benchmarkSpec(refs: string[], limit: number | null = null): StudioTaskSpec {
  const s = emptySpec(null);
  return { ...s, benchmarks: refs.map((ref) => ({ ref, args: {} })), params: { ...s.params, limit } };
}

/**
 * The preview set of a spec: POST /preview once per (relevant) spec, then poll GET while it renders.
 * `download()` asks again with download=true; `cancel()` stops the render job.
 */
export function usePreviewSet(spec: StudioTaskSpec | null) {
  const qc = useQueryClient();
  const key = useMemo(() => (spec && spec.benchmarks.length ? specKey(spec) : null), [spec]);
  const [download, setDownload] = useState(0);
  const created = useQuery({
    queryKey: ["preview", "create", key, download],
    queryFn: () => createPreview(spec!, download > 0),
    enabled: !!key,
    staleTime: Infinity,
    gcTime: 60_000,
    retry: false,
  });
  const id = created.data?.id;
  // One poll per POST answer (its timestamp is part of the key): a new POST (download) starts a fresh poll.
  const poll = useQuery({
    queryKey: ["preview", "set", id, created.dataUpdatedAt],
    queryFn: () => getPreview(id!),
    enabled: !!id && setBusy(created.data),
    refetchInterval: (q) => (setBusy(q.state.data ?? created.data) ? PREVIEW_POLL_MS : false),
    retry: false,
  });
  const data = poll.data ?? created.data;
  const cancel = useCallback(async () => {
    if (data?.job && jobBusy(data.job)) {
      await cancelPreviewJob(data.job.id);
      await qc.invalidateQueries({ queryKey: ["preview", "set", id] });
    }
  }, [data, id, qc]);
  return {
    data,
    error: created.error ?? poll.error,
    isLoading: created.isLoading,
    download: () => setDownload((n) => n + 1),
    retry: () => void created.refetch(),
    cancel,
  };
}

/** Start (or reuse) a length report for a ready set and poll it while counting. */
export function useLengths(setId: string | undefined, req: LengthsRequest | null, query: LengthsQuery) {
  const qc = useQueryClient();
  const reqKey = req ? JSON.stringify(req) : null;
  const [refresh, setRefresh] = useState(0);
  const started = useQuery({
    queryKey: ["preview", "lengths-start", setId, reqKey, refresh],
    queryFn: () => startLengths(setId!, { ...req!, refresh: refresh > 0 }),
    enabled: !!setId && !!req,
    staleTime: Infinity,
    gcTime: 60_000,
    retry: false,
  });
  const key = started.data?.key;
  const report = useQuery({
    queryKey: ["preview", "lengths", setId, key, started.dataUpdatedAt, query],
    queryFn: () => getLengths(setId!, key!, query),
    enabled: !!key,
    placeholderData: keepPreviousData,
    refetchInterval: (q) => ((q.state.data ?? started.data)?.state === "running" ? PREVIEW_POLL_MS : false),
    retry: false,
  });
  // A placeholder (previous query) only stands in while the report itself is ready (e.g. a new context length).
  const data: LengthReport | undefined =
    (report.data && !report.isPlaceholderData && report.data.key === key ? report.data : undefined) ??
    (started.data?.state === "ready" && report.data?.key === key ? report.data : started.data);
  return {
    data,
    error: started.error ?? report.error,
    isLoading: started.isLoading || (!!key && report.isLoading && !data),
    recount: () => setRefresh((n) => n + 1),
    cancel: async () => {
      if (data?.job && jobBusy(data.job)) {
        await cancelPreviewJob(data.job.id);
        await qc.invalidateQueries({ queryKey: ["preview", "lengths", setId, key] });
      }
    },
  };
}

/** `readyUnits` keys the list to the units rendered so far, so it refetches when another one finishes. */
export const usePreviewSamples = (setId: string | undefined, q: PreviewSamplesQuery, enabled = true, readyUnits = "") =>
  useQuery({
    queryKey: ["preview", "samples", setId, readyUnits, q],
    queryFn: () => listPreviewSamples(setId!, q),
    enabled: !!setId && enabled,
    placeholderData: keepPreviousData,
    retry: false,
  });
