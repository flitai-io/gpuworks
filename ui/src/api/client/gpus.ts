import { getJSON, sendJSON, listQueryString, type ListQuery } from "../http";
import type { GPUListResponse, GPUPage } from "../gpus";
import type { DGPUListResponse } from "../dgpus";

export const gpusApi = {
  changeVFPool: (node: string, change: { uuid: string; pcie_bdf: string; from_count: 0 | 2 | 4; count: 0 | 2 | 4 }) =>
    sendJSON<{ count: number }>("POST", `/api/v1/nodes/${encodeURIComponent(node)}/gpus/vf-pool`, change),
  gpus: () => getJSON<GPUListResponse>("/api/v1/gpus"),
  gpusPage: (query: ListQuery) => getJSON<GPUPage>(`/api/v1/gpus?${listQueryString(query)}`),
  dgpus: () => getJSON<DGPUListResponse>("/api/v1/dgpus"),
};
