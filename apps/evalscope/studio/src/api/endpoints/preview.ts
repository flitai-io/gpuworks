// Question preview and input lengths (api.md §14).
import { buildQuery, request } from "../client";
import type { LengthReport, LengthsRequest, PreviewJob, PreviewSamplePage, PreviewSet, StudioTaskSpec } from "../types";

const enc = encodeURIComponent;

export const createPreview = (spec: StudioTaskSpec, download = false) =>
  request<PreviewSet>("POST", "/preview", { spec, download });
export const getPreview = (id: string) => request<PreviewSet>("GET", `/preview/${enc(id)}`);

export type PreviewSamplesQuery = {
  unit?: string;
  subset?: string;
  q?: string;
  order?: "index" | "random" | "longest";
  seed?: number;
  page?: number;
  page_size?: number;
  lengths?: string;
};
export const listPreviewSamples = (id: string, q: PreviewSamplesQuery) =>
  request<PreviewSamplePage>("GET", `/preview/${enc(id)}/samples${buildQuery(q)}`);

export const startLengths = (id: string, body: LengthsRequest) =>
  request<LengthReport>("POST", `/preview/${enc(id)}/lengths`, body);

export type LengthsQuery = {
  context_length?: number;
  max_tokens?: number;
  bins?: number;
  unit?: string;
  subset?: string;
};
export const getLengths = (id: string, key: string, q: LengthsQuery = {}) =>
  request<LengthReport>("GET", `/preview/${enc(id)}/lengths/${enc(key)}${buildQuery(q)}`);

export const getPreviewJob = (id: string) => request<PreviewJob>("GET", `/preview/jobs/${enc(id)}`);
export const cancelPreviewJob = (id: string) => request<PreviewJob>("POST", `/preview/jobs/${enc(id)}/cancel`);
