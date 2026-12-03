// Client for an app instance's workspaces as an administrator sees them
// (docs/reference/app-platform-api.md "Workspaces"): long-lived containers an
// app creates through the platform API, one node each, holding whole cards
// while they run. The wire types mirror internal/server/api/dto/app_workspaces.go;
// the server computes every state, action and command line.
import { getJSON, sendJSON, type List } from "./api";
import type { AppJobRunFailure } from "./appJobsApi";

export type WorkspaceState = "waiting" | "pending" | "pulling" | "starting" | "running" | "stopping" | "stopped" | "failed" | "snapshotting" | "deleting";
export type WorkspaceAction = "stop" | "start" | "restart" | "delete" | "recreate" | "snapshot" | "open_port" | "terminal";

export interface AppWorkspaceGPUs {
  indexes?: number[];
  rule?: string;
  count?: number;
}

export interface AppWorkspaceMount {
  kind: "data" | "storage" | "model" | string;
  source_path?: string;
  storage_id?: number;
  model_id?: number;
  target: string;
  read_only: boolean;
}

export interface AppWorkspacePort {
  name: string;
  port: number;
  protocol: "http" | "tcp" | string;
  host_port: number;
  /** The entry port serving an http port while it is open; 0 when not open. */
  entry_port: number;
}

export interface AppWorkspaceSnapshot {
  seq: number;
  name: string;
  description: string;
  ref: string;
  exclude: string[];
  state: "running" | "succeeded" | "failed" | string;
  failure: AppJobRunFailure | null;
  max_bytes: number;
  size_bytes: number;
  image_id: number;
  started_at: string | null;
  finished_at: string | null;
}

export interface AppWorkspaceActivity {
  last_terminal_at: string | null;
  last_tunnel_at: string | null;
  last_http_at: string | null;
}

export interface AppWorkspace {
  id: string;
  instance_id: string;
  instance_name: string;
  app: string;
  name: string;
  description: string;
  state: WorkspaceState | string;
  desired: "running" | "stopped" | "deleted" | string;
  failure: AppJobRunFailure | null;
  node: { uuid: string; name: string; online: boolean };
  image: string;
  command: string[];
  args: string[];
  env: Record<string, string>;
  labels: Record<string, string>;
  mounts: AppWorkspaceMount[];
  ports: AppWorkspacePort[];
  gpus: AppWorkspaceGPUs;
  gpu_indexes: number[];
  last_gpu_indexes: number[];
  shm_bytes: number;
  user: string;
  working_dir: string;
  /** The user connect.ssh_command logs in as; absent from an older server. */
  ssh_user?: string;
  wait: { since: string; deadline: string; reason: AppJobRunFailure | null } | null;
  max_lifetime_seconds: number;
  stops_at: string | null;
  created_via: string;
  created_by: { id: number; username: string } | null;
  created_at: string;
  updated_at: string;
  started_at: string | null;
  stopped_at: string | null;
  activity: AppWorkspaceActivity;
  snapshot: AppWorkspaceSnapshot | null;
  connect: { ssh_command?: string; forward_commands: { port: string; command: string }[] };
  actions: (WorkspaceAction | string)[];
}

export interface AppWorkspacePortOpen {
  url: string;
  entry_port: number;
}

const workspacePath = (id: string, rest = "") => `/api/v1/app-workspaces/${encodeURIComponent(id)}${rest}`;

export const appWorkspacesApi = {
  /** An instance's workspaces, oldest first. */
  list: (instanceID: string) => getJSON<List<AppWorkspace>>(`/api/v1/app-instances/${encodeURIComponent(instanceID)}/workspaces`),
  get: (id: string) => getJSON<AppWorkspace>(workspacePath(id)),
  stop: (id: string) => sendJSON<AppWorkspace>("POST", workspacePath(id, "/stop")),
  /** Starts it with the cards it asked for last, or with none (withoutGPUs). */
  start: (id: string, withoutGPUs = false) => sendJSON<AppWorkspace>("POST", workspacePath(id, "/start"), withoutGPUs ? { without_gpus: true } : {}),
  restart: (id: string) => sendJSON<AppWorkspace>("POST", workspacePath(id, "/restart")),
  snapshot: (id: string, name: string, description = "") => sendJSON<AppWorkspace>("POST", workspacePath(id, "/snapshot"), description ? { name, description } : { name }),
  remove: (id: string) => sendJSON<void>("DELETE", workspacePath(id)),
  /** A one-time URL on an entry port that opens an http port. */
  openPort: (id: string, port: string) => sendJSON<AppWorkspacePortOpen>("POST", workspacePath(id, `/ports/${encodeURIComponent(port)}/open`)),
};

/** The console page that opens a terminal in the workspace's container (a tab of its own). */
export function workspaceTerminalPath(ws: Pick<AppWorkspace, "id" | "node">): string {
  return `/nodes/${encodeURIComponent(ws.node.uuid)}/terminal?${new URLSearchParams({ target: "container", workspace: ws.id })}`;
}
