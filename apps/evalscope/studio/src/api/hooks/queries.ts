import { keepPreviousData, useQuery, useQueryClient } from "@tanstack/react-query";
import * as lib from "../endpoints/library";
import * as tasks from "../endpoints/tasks";
import * as custom from "../endpoints/custom";
import { ACTIVE_STATUSES, type SamplesQuery, type TaskStatus } from "../types";

export const isActive = (s: TaskStatus | undefined) => !!s && ACTIVE_STATUSES.includes(s);

export const TASK_POLL_MS = 2000;
export const LIST_POLL_MS = 3000;

export const qk = {
  info: ["info"] as const,
  models: ["models"] as const,
  endpoints: ["endpoints"] as const,
  suites: ["suites"] as const,
  catalog: (p: object) => ["catalog", "benchmarks", p] as const,
  metrics: ["catalog", "metrics"] as const,
  filters: ["catalog", "filters"] as const,
  templates: (p: object) => ["templates", p] as const,
  template: (id: string) => ["template", id] as const,
  tasks: (p: object) => ["tasks", p] as const,
  task: (id: string) => ["task", id] as const,
  progress: (id: string) => ["task", id, "progress"] as const,
  results: (id: string) => ["task", id, "results"] as const,
  samples: (id: string, p: object) => ["task", id, "samples", p] as const,
  log: (id: string) => ["task", id, "log"] as const,
  compare: (ids: string[]) => ["compare", ids] as const,
  compareSamples: (p: object) => ["compare", "samples", p] as const,
  benchmarks: ["benchmarks"] as const,
  benchmark: (name: string) => ["benchmark", name] as const,
  benchmarkRows: (name: string, p: object) => ["benchmark", name, "rows", p] as const,
  extractors: ["extractors"] as const,
  judges: ["judges"] as const,
  scorers: ["scorers"] as const,
  scorer: (name: string) => ["scorer", name] as const,
  legacyDatasets: ["legacy", "datasets"] as const,
  datasetCache: ["legacy", "cache"] as const,
};

export const useInfo = () => useQuery({ queryKey: qk.info, queryFn: lib.getInfo, staleTime: 60_000 });
export const useModels = () => useQuery({ queryKey: qk.models, queryFn: () => lib.listModels(false) });
export const useEndpoints = () => useQuery({ queryKey: qk.endpoints, queryFn: lib.listEndpoints });
export const useSuites = () => useQuery({ queryKey: qk.suites, queryFn: lib.listSuites });
export const useCatalogBenchmarks = (p: lib.CatalogQuery = {}) =>
  useQuery({ queryKey: qk.catalog(p), queryFn: () => lib.listCatalogBenchmarks(p), placeholderData: keepPreviousData });
export const useMetricsCatalog = () =>
  useQuery({ queryKey: qk.metrics, queryFn: lib.getMetricsCatalog, staleTime: 300_000 });
export const useFiltersCatalog = () =>
  useQuery({ queryKey: qk.filters, queryFn: lib.getFiltersCatalog, staleTime: 300_000 });

export const useTemplates = (p: lib.TemplateQuery) =>
  useQuery({ queryKey: qk.templates(p), queryFn: () => lib.listTemplates(p), placeholderData: keepPreviousData });
export const useTemplate = (id: string | undefined) =>
  useQuery({ queryKey: qk.template(id ?? ""), queryFn: () => lib.getTemplate(id!), enabled: !!id });

export const useTasks = (p: tasks.TaskQuery, opts: { poll?: boolean } = {}) =>
  useQuery({
    queryKey: qk.tasks(p),
    queryFn: () => tasks.listTasks(p),
    placeholderData: keepPreviousData,
    // Poll only while the visible page has active rows (ui-pages §5.2).
    refetchInterval: (q) =>
      opts.poll !== false && q.state.data?.items.some((t) => isActive(t.status)) ? LIST_POLL_MS : false,
  });

export const useTask = (id: string) =>
  useQuery({
    queryKey: qk.task(id),
    queryFn: () => tasks.getTask(id),
    refetchInterval: (q) => (isActive(q.state.data?.status) ? TASK_POLL_MS * 5 : false),
  });

export const useTaskProgress = (id: string, enabled: boolean) =>
  useQuery({
    queryKey: qk.progress(id),
    queryFn: () => tasks.getTaskProgress(id),
    enabled,
    refetchInterval: (q) => (isActive(q.state.data?.status) || !q.state.data ? TASK_POLL_MS : false),
  });

export const useResults = (id: string, poll: boolean) =>
  useQuery({
    queryKey: qk.results(id),
    queryFn: () => tasks.getResults(id),
    refetchInterval: poll ? TASK_POLL_MS * 5 : false,
  });

export const useSamples = (id: string, p: SamplesQuery, enabled = true) =>
  useQuery({
    queryKey: qk.samples(id, p),
    queryFn: () => tasks.listSamples(id, p),
    enabled: enabled && !!p.benchmark,
    placeholderData: keepPreviousData,
    retry: false,
  });

export const useCompare = (ids: string[]) =>
  useQuery({ queryKey: qk.compare(ids), queryFn: () => tasks.getCompare(ids), enabled: ids.length >= 2 });

export const useBenchmarks = () => useQuery({ queryKey: qk.benchmarks, queryFn: () => custom.listBenchmarks() });
export const useBenchmark = (name: string | undefined) =>
  useQuery({ queryKey: qk.benchmark(name ?? ""), queryFn: () => custom.getBenchmark(name!), enabled: !!name });
// The editors link out to "new extractor / judge / scorer" in another tab, so these lists refresh when the
// user comes back to this one.
const libraryList = { refetchOnWindowFocus: "always" } as const;
export const useExtractors = () =>
  useQuery({ queryKey: qk.extractors, queryFn: custom.listExtractors, ...libraryList });
export const useJudges = () => useQuery({ queryKey: qk.judges, queryFn: custom.listJudges, ...libraryList });
export const useScorers = () => useQuery({ queryKey: qk.scorers, queryFn: custom.listScorers, ...libraryList });
export const useScorer = (name: string | undefined) =>
  useQuery({ queryKey: qk.scorer(name ?? ""), queryFn: () => custom.getScorer(name!), enabled: !!name });
export const useLegacyDatasets = (enabled = true) =>
  useQuery({ queryKey: qk.legacyDatasets, queryFn: custom.listLegacyDatasets, enabled, retry: false });
export const useDatasetCache = (enabled = true) =>
  useQuery({ queryKey: qk.datasetCache, queryFn: custom.getDatasetCache, enabled, retry: false });

/** Invalidate everything that shows a task (list, detail, progress, results). */
export function useInvalidateTasks() {
  const qc = useQueryClient();
  return (id?: string) => {
    void qc.invalidateQueries({ queryKey: ["tasks"] });
    if (id) void qc.invalidateQueries({ queryKey: ["task", id] });
  };
}
