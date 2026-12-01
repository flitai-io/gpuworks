// Custom benchmarks, scoring library and the patch (r3) dataset endpoints.
import { buildQuery, rawRequest, request, studioUrl, uploadFiles } from "../client";
import type {
  BenchmarkInput,
  BenchmarkKind,
  BenchmarkRow,
  CustomBenchmark,
  DatasetCacheImportResponse,
  DatasetCacheResponse,
  Extractor,
  ExtractorInput,
  ExtractorTestResponse,
  FilterStep,
  Items,
  JudgeRenderResponse,
  JudgeSaveResponse,
  JudgeSample,
  JudgeTemplate,
  JudgeTestResult,
  LegacyDataset,
  LegacyDatasetList,
  LegacyDatasetPreview,
  ModelRef,
  Page,
  PreviewRequest,
  PreviewResponse,
  Scorer,
  ScorerInput,
  ScorerSummary,
  ScorerTestRequest,
  ScorerTestResponse,
  UploadResponse,
} from "../types";

const enc = encodeURIComponent;

// §9 custom benchmarks
export const uploadBenchmarkFiles = (files: File[], onProgress?: (p: number) => void) =>
  uploadFiles<UploadResponse>(studioUrl("/benchmarks/uploads"), files, onProgress);
export const getUpload = (id: string) => request<UploadResponse>("GET", `/benchmarks/uploads/${enc(id)}`);
export const previewBenchmark = (body: PreviewRequest, init?: { signal?: AbortSignal }) =>
  request<PreviewResponse>("POST", "/benchmarks/preview", body, init);
export const listBenchmarks = (q: { q?: string; kind?: BenchmarkKind } = {}) =>
  request<Items<CustomBenchmark>>("GET", `/benchmarks${buildQuery(q)}`);
export const getBenchmark = (name: string) => request<CustomBenchmark>("GET", `/benchmarks/${enc(name)}`);
export const createBenchmark = (body: BenchmarkInput & { name: string }) =>
  request<CustomBenchmark>("POST", "/benchmarks", body);
export const updateBenchmark = (name: string, body: BenchmarkInput) =>
  request<CustomBenchmark>("PUT", `/benchmarks/${enc(name)}`, body);
export const deleteBenchmark = (name: string) => request<void>("DELETE", `/benchmarks/${enc(name)}`);
export const listBenchmarkRows = (
  name: string,
  q: { subset?: string; page?: number; page_size?: number; errors_only?: boolean },
) => request<Page<BenchmarkRow>>("GET", `/benchmarks/${enc(name)}/rows${buildQuery(q)}`);
export const benchmarkFileUrl = (name: string, file: string) =>
  studioUrl(`/benchmarks/${enc(name)}/files/${enc(file)}`);
export const benchmarkExportUrl = (name: string) => studioUrl(`/benchmarks/${enc(name)}/export?format=jsonl`);

// §10.1 extractors
export const listExtractors = () => request<Items<Extractor>>("GET", "/extractors");
export const getExtractor = (id: string) => request<Extractor>("GET", `/extractors/${enc(id)}`);
export const createExtractor = (body: ExtractorInput) => request<Extractor>("POST", "/extractors", body);
export const updateExtractor = (id: string, body: ExtractorInput) =>
  request<Extractor>("PUT", `/extractors/${enc(id)}`, body);
export const deleteExtractor = (id: string) => request<void>("DELETE", `/extractors/${enc(id)}`);
export const testExtractor = (filters: FilterStep[], outputs: string[]) =>
  request<ExtractorTestResponse>("POST", "/extractors/test", { filters, outputs });

// §10.2 judges
export type JudgeInput = Omit<JudgeTemplate, "id" | "builtin" | "revision"> & { revision?: number };
export const listJudges = () => request<Items<JudgeTemplate>>("GET", "/judges");
export const getJudge = (id: string) => request<JudgeTemplate>("GET", `/judges/${enc(id)}`);
export const createJudge = (body: JudgeInput) => request<JudgeSaveResponse>("POST", "/judges", body);
export const updateJudge = (id: string, body: JudgeInput) =>
  request<JudgeSaveResponse>("PUT", `/judges/${enc(id)}`, body);
export const deleteJudge = (id: string) => request<void>("DELETE", `/judges/${enc(id)}`);
export const renderJudge = (template: JudgeInput, sample: JudgeSample) =>
  request<JudgeRenderResponse>("POST", "/judges/render", { template, sample });
export const testJudge = (body: {
  template: JudgeInput;
  judge_model: ModelRef;
  api_keys: Record<string, string>;
  rows: JudgeSample[];
}) => request<{ results: JudgeTestResult[] }>("POST", "/judges/test", body);

// §10.3 scorers
export const listScorers = () => request<Items<ScorerSummary>>("GET", "/scorers");
export const getScorer = (name: string) => request<Scorer>("GET", `/scorers/${enc(name)}`);
export const createScorer = (body: ScorerInput) => request<Scorer>("POST", "/scorers", body);
export const updateScorer = (name: string, body: ScorerInput) => request<Scorer>("PUT", `/scorers/${enc(name)}`, body);
export const deleteScorer = (name: string) => request<void>("DELETE", `/scorers/${enc(name)}`);
export const testScorer = (body: ScorerTestRequest) => request<ScorerTestResponse>("POST", "/scorers/test", body);

// Patch endpoints called directly (api.md §0.3; shapes in build/apps/evalscope/README.md §5/§6).
export const LEGACY_DATASETS = "/api/v1/datasets/custom";
export const listLegacyDatasets = () => rawRequest<LegacyDatasetList>("GET", LEGACY_DATASETS);
export const previewLegacyDataset = (name: string, subset?: string, limit = 5) =>
  rawRequest<LegacyDatasetPreview>("GET", `${LEGACY_DATASETS}/${enc(name)}/preview${buildQuery({ subset, limit })}`);
export const deleteLegacyDataset = (name: string) => rawRequest<void>("DELETE", `${LEGACY_DATASETS}/${enc(name)}`);
export const uploadLegacyDataset = (
  files: File[],
  fields: { type: string; name: string; subset?: string; replace?: boolean },
  onProgress?: (p: number) => void,
) =>
  uploadFiles<LegacyDataset>(LEGACY_DATASETS, files, onProgress, {
    type: fields.type,
    name: fields.name,
    ...(fields.subset ? { subset: fields.subset } : {}),
    ...(fields.replace ? { replace: "1" } : {}),
  });

export const DATASET_CACHE = "/api/v1/datasets/cache";
export const getDatasetCache = () => rawRequest<DatasetCacheResponse>("GET", DATASET_CACHE);
export const importDatasetCache = (
  file: File,
  fields: { dataset_id?: string; revision?: string; replace?: boolean },
  onProgress?: (p: number) => void,
) =>
  uploadFiles<DatasetCacheImportResponse>(DATASET_CACHE, [file], onProgress, {
    ...(fields.dataset_id ? { dataset_id: fields.dataset_id } : {}),
    ...(fields.revision ? { revision: fields.revision } : {}),
    ...(fields.replace ? { replace: "1" } : {}),
  });
