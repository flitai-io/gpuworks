// What holds a node (GET /api/v1/nodes/{uuid}/occupants) and the latest
// acceptance results of its cards (GET /api/v1/nodes/{uuid}/job-results).
// The wire types mirror the server's DTOs; the occupants route answers
// administrators in full and everyone else with inference instances only.
import { getJSON } from "./api";
import type { LocalizedLabel } from "./tasksApi";

export type OccupantKind = "inference_instance" | "app_instance" | "app_job_run" | "app_workspace";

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
  unit: string;
}

/** What a check is about: kind is node, gpu or link; gpu_index the host's card number, null when it names none. */
export interface JobCheckEntity {
  kind: string;
  gpu_index: number | null;
}

/** One check of a job's result file (docs/reference/app-format.md, the result file). */
export interface JobCheck {
  id: string;
  status: JobCheckStatus;
  entity: JobCheckEntity | null;
  /** The app's own failure code and its values; "" and {} when none. */
  code: string;
  params: Record<string, string>;
  metrics: JobCheckMetric[];
  /** The app's wording of the check; empty strings when it gave none. */
  title: LocalizedLabel;
}

/** One card's latest checks: the run that reported them, its instance, app and job, and when. */
export interface GpuJobResult {
  gpu_index: number;
  run_id: string;
  instance_id: string;
  instance_name: string;
  app: string;
  job: string;
  recorded_at: string;
  checks: JobCheck[];
}

export interface NodeJobResults {
  node_uuid: string;
  gpus: GpuJobResult[];
}

export const nodeOccupantsApi = {
  occupants: (uuid: string, signal?: AbortSignal) => getJSON<NodeOccupants>(`/api/v1/nodes/${encodeURIComponent(uuid)}/occupants`, signal),
  /**
   * The latest checks of each card the node's job runs reported on, across
   * apps. The server reads its newest 500 checks (`?limit=` takes 1-2000, of
   * checks, not of cards), so no limit is sent. A 404 is a node that does not
   * exist, an error like any other.
   */
  jobResults: (uuid: string, signal?: AbortSignal) => getJSON<NodeJobResults>(`/api/v1/nodes/${encodeURIComponent(uuid)}/job-results`, signal),
};
