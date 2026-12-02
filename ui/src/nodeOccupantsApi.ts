// What holds a node (GET /api/v1/nodes/{uuid}/occupants) and the latest
// acceptance results of its cards (GET /api/v1/nodes/{uuid}/job-results).
// The wire types mirror the server's DTOs; the occupants route answers
// administrators in full and everyone else with inference instances only.
import { getJSON, localizedResponseError } from "./api";
import type { LocalizedLabel } from "./tasksApi";

export type OccupantKind = "inference_instance" | "app_instance" | "app_job_run";

export interface Occupant {
  kind: OccupantKind | string;
  id: string;
  name: string;
  link: string;
  parent: { kind: string; id: string; name: string } | null;
  /** The cards it holds; an app instance holds none. */
  cards: number[];
  ports: number[];
  state: string;
  state_label: LocalizedLabel;
  started_at: string | null;
}

export interface NodeOccupants {
  items: Occupant[];
  /** Kinds the server could not read this time: the list is incomplete. */
  unavailable: string[];
}

export type JobCheckStatus = "pass" | "warn" | "fail" | "skip" | "na";

export interface JobCheckMetric {
  name: string;
  value: number;
  unit?: string;
}

export interface JobCheck {
  id: string;
  status: JobCheckStatus;
  code?: string;
  params?: Record<string, unknown>;
  metrics?: JobCheckMetric[];
  title?: LocalizedLabel;
  run_id?: string;
  at?: string;
}

export interface GpuJobResults {
  gpu_index: number;
  checks: JobCheck[];
}

export interface NodeJobResults {
  items: GpuJobResults[];
}

export const nodeOccupantsApi = {
  occupants: (uuid: string, signal?: AbortSignal) => getJSON<NodeOccupants>(`/api/v1/nodes/${encodeURIComponent(uuid)}/occupants`, signal),
  /**
   * The latest acceptance checks per card, or null when the server has no such
   * route (an older server answers 404): the section is then not shown.
   */
  async jobResults(uuid: string, limit = 5, signal?: AbortSignal): Promise<NodeJobResults | null> {
    const path = `/api/v1/nodes/${encodeURIComponent(uuid)}/job-results?limit=${limit}`;
    const res = await fetch(path, { signal, credentials: "include" });
    // A missing route answers a bare 404 without a product code, so the status is read here.
    if (res.status === 404) return null;
    if (!res.ok) throw await localizedResponseError(res, `${path}: ${res.status}`);
    return res.json();
  },
};
