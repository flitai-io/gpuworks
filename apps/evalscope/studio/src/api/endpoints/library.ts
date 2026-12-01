// Library objects shared by all instances: endpoints, models, catalog, suites, templates.
import { buildQuery, request } from "../client";
import type {
  CatalogBenchmark,
  CompileResponse,
  DraftCreated,
  Endpoint,
  EndpointInput,
  EndpointTestInput,
  EndpointTestResult,
  FilterInfo,
  Items,
  MetricsCatalog,
  ModelsResponse,
  Page,
  StudioInfo,
  StudioTaskSpec,
  Suite,
  Template,
  TemplateInput,
  TemplateKind,
  TemplateSummary,
  ValidateYamlResponse,
} from "../types";

const enc = encodeURIComponent;

export const getInfo = () => request<StudioInfo>("GET", "/info");

export const listEndpoints = () => request<Items<Endpoint>>("GET", "/endpoints");
export const getEndpoint = (id: string) => request<Endpoint>("GET", `/endpoints/${enc(id)}`);
export const createEndpoint = (body: EndpointInput) => request<Endpoint>("POST", "/endpoints", body);
export const updateEndpoint = (id: string, body: EndpointInput) =>
  request<Endpoint>("PUT", `/endpoints/${enc(id)}`, body);
export const deleteEndpoint = (id: string) => request<void>("DELETE", `/endpoints/${enc(id)}`);
export const testEndpoint = (id: string, opts: { model?: string; chat?: boolean }) =>
  request<EndpointTestResult>("POST", `/endpoints/${enc(id)}/test`, opts);
export const testEndpointConfig = (body: EndpointTestInput) =>
  request<EndpointTestResult>("POST", "/endpoints/test", body);

export const listModels = (refresh = false) => request<ModelsResponse>("GET", `/models${buildQuery({ refresh })}`);

export type CatalogQuery = { category?: string; tag?: string; q?: string; include_all?: boolean };
export const listCatalogBenchmarks = (q: CatalogQuery = {}) =>
  request<Items<CatalogBenchmark>>("GET", `/catalog/benchmarks${buildQuery(q)}`);
export const getCatalogBenchmark = (ref: string) =>
  request<CatalogBenchmark & { description_full?: string }>("GET", `/catalog/benchmarks/${enc(ref)}`);
export const getMetricsCatalog = () => request<MetricsCatalog>("GET", "/catalog/metrics");
export const getFiltersCatalog = () => request<Items<FilterInfo>>("GET", "/catalog/filters");

export const compileSpec = (spec: StudioTaskSpec, init?: { signal?: AbortSignal }) =>
  request<CompileResponse>("POST", "/compile", { spec }, init);
export const validateYaml = (spec: StudioTaskSpec, task_config_yaml: string, init?: { signal?: AbortSignal }) =>
  request<ValidateYamlResponse>("POST", "/validate-yaml", { spec, task_config_yaml }, init);

export const listSuites = () => request<Items<Suite>>("GET", "/suites");

export type TemplateQuery = { kind?: TemplateKind; q?: string; page?: number; page_size?: number };
export const listTemplates = (q: TemplateQuery = {}) =>
  request<Page<TemplateSummary>>("GET", `/templates${buildQuery(q)}`);
export const getTemplate = (id: string) => request<Template>("GET", `/templates/${enc(id)}`);
export const createTemplate = (body: TemplateInput) => request<Template>("POST", "/templates", body);
export const updateTemplate = (id: string, body: TemplateInput) =>
  request<Template>("PUT", `/templates/${enc(id)}`, body);
export const deleteTemplate = (id: string) => request<void>("DELETE", `/templates/${enc(id)}`);
export const duplicateTemplate = (id: string) => request<Template>("POST", `/templates/${enc(id)}/duplicate`);

export type { DraftCreated };
