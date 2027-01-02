// Client for compute containers (docs/reference/api.md "Compute containers"). The wire types mirror the server's compute container DTOs.
// What a viewer may do to a container or a volume is its `actions`: the
// console shows a control exactly when the server lists it.
import { getJSON, listQueryString, sendJSON, type List, type ListPage, type ListQuery } from "./api";

export type ComputeContainerState =
  | "moving" | "waiting" | "pending" | "pulling" | "prepared" | "starting" | "running"
  | "stopping" | "stopped" | "failed" | "snapshotting" | "deleting";

export type ComputeContainerAction =
  | "start" | "stop" | "restart" | "delete" | "save_image" | "move"
  | "edit_ports" | "edit_ssh_keys" | "edit_network" | "keep" | "connect" | "logs" | "open_port";

export type PortProtocol = "http" | "tcp";
export type PortVisibility = "public" | "private" | "password";

/** What containers reach; `site` is one container's alone and follows the site's policy. */
export type NetworkMode = "site" | "open" | "internet" | "allowlist";

export interface ComputeContainerReach {
  mode: NetworkMode;
  allow_networks: string[];
  deny_networks: string[];
}

export interface ComputeContainerPort {
  port: number;
  name: string;
  protocol: PortProtocol;
  visibility: PortVisibility;
  url: string;
  address: string;
  /** Why the port has no address, as a product code. */
  unavailable?: string;
}

export type VolumeAction = "resize" | "delete" | "restore" | "purge";

export interface ComputeContainerVolume {
  id: string;
  name: string;
  owner_id: number;
  owner: string;
  storage_id: number;
  storage: string;
  /** Usable from every node of the storage; otherwise only on `node`. */
  shared: boolean;
  /** Containers on several nodes can mount it at once. */
  together: boolean;
  node_uuid: string;
  node: string;
  /** 0 is no limit. */
  limit_bytes: number;
  used_bytes: number | null;
  measured_at: string | null;
  enforced: boolean;
  /** The least limit_bytes can be changed to. */
  min_limit_bytes: number;
  /** The container that has it mounted, if any. */
  compute_container_id: string;
  state: "active" | "trashing" | "trashed" | "restoring" | "deleting";
  purge_at: string | null;
  actions: VolumeAction[];
  created_at: string;
}

/** An image saved from a container; `node` is the one that saved it, another has it once a container was moved there. */
export interface ComputeContainerSavedImage {
  id: number;
  name: string;
  /** What a create request names it by. */
  image: string;
  owner_id: number;
  owner: string;
  /** The container it was saved from, which may be gone. */
  compute_container_id: string;
  node_uuid: string;
  node: string;
  size_bytes: number;
  in_use: boolean;
  /** Deleted, while its node still has files to remove. */
  deleting: boolean;
  /** Where it was last pushed or is being pushed to. A pushed image starts on every node. */
  registry_image: string;
  push_state: "" | "pushing" | "pushed" | "failed";
  /** Why the push failed, in the runtime's words. */
  push_message: string;
  actions: ("delete" | "push")[];
  created_at: string;
}

export interface ComputeContainerSSHKey {
  id: number;
  name: string;
  fingerprint: string;
  owner_id: number;
  owner: string;
}

export interface ComputeContainer {
  id: string;
  name: string;
  owner_id: number;
  owner: string;
  state: ComputeContainerState;
  code?: string;
  message?: string;
  node_uuid: string;
  node: string;
  image: string;
  template: string;
  /** Whoever logs in to it is root on its node, which it has to itself. */
  privileged: boolean;
  gpu: { vendor: string; model: string; count: number; indexes: number[] };
  cpu_millis: number;
  memory_bytes: number;
  volume: ComputeContainerVolume | null;
  mounts: { kind: "model" | "shared"; id: number; target: string }[];
  ports: ComputeContainerPort[];
  /** How far the node is with the image; null while it does not pull. */
  pull: ComputeContainerPull | null;
  /** Another container's files are being copied to this one, or that failed. */
  move: ComputeContainerMove | null;
  /** The container this one's files are being copied to. */
  moving_to?: string;
  snapshot: { name: string; state: string; code?: string; message?: string; size_bytes: number } | null;
  /** The keys that open it over SSH, each with the account it belongs to. */
  ssh_keys: ComputeContainerSSHKey[];
  network: ComputeContainerReach;
  /** The site lets users in over SSH; the command and the config are empty until the container runs. */
  ssh_gateway: boolean;
  ssh_command: string;
  ssh_config: string;
  system_disk_bytes: number | null;
  unisolated: boolean;
  /** Which numbers it reads of the whole machine: programs see these, its limits hold all the same. */
  limits_hidden: "" | "cpu" | "cpu_memory";
  /** How the program of the running container ended; the container stays up. */
  program_exit_code: number | null;
  /** Earlier requests for the same card, while it waits. */
  queue_ahead: number | null;
  wait_deadline: string | null;
  idle_since: string | null;
  idle_stop_at: string | null;
  idle_stop_soon: boolean;
  actions: ComputeContainerAction[];
  created_at: string;
  started_at: string | null;
  stopped_at: string | null;
}

export interface ComputeContainerPull {
  bytes_done: number;
  /** About, and it grows while layers are still being found; null when it is not known. */
  bytes_total: number | null;
}

export interface ComputeContainerMove {
  from: string;
  /** Empty while it waits for a node or for its turn. */
  step: "" | "saving" | "system_disk" | "volume";
  bytes_done: number;
  /** About; null when it is not known. */
  bytes_total: number | null;
}

export interface ComputeContainerMoveRequest {
  name?: string;
  gpu?: GPURequest;
  size?: Partial<ComputeContainerSize>;
}

/** CPU and memory; 0 or left out in a request is the site's own. */
export interface ComputeContainerSize {
  cpu_millis: number;
  memory_bytes: number;
}

export interface GPURequest {
  vendor?: string;
  model?: string;
  /** Left out for a privileged container, which has the whole node. */
  count?: number;
  node_uuid?: string;
  gpu_indexes?: number[];
}

export interface PortRequest {
  port: number;
  name?: string;
  protocol?: PortProtocol;
  visibility?: PortVisibility;
  /** With the visibility password only. */
  password?: string;
}

export interface ComputeContainerCreateRequest {
  name: string;
  image: string;
  template?: string;
  /** Root on the node, which it gets whole; for platform administrators. */
  privileged?: boolean;
  gpu: GPURequest;
  size?: Partial<ComputeContainerSize>;
  /** An existing volume by id, or a new one by name and storage. */
  volume?: { id: string } | { name: string; storage_id: number; limit_bytes?: number; hard_limit?: boolean };
  mounts?: { kind: "model" | "shared"; id: number }[];
  ports?: PortRequest[];
  env?: Record<string, string>;
  /** Run the image's own program; an entrypoint or command implies it. */
  run_program?: boolean;
  entrypoint?: string[];
  command?: string[];
  /** The creator's own keys that open it over SSH. */
  ssh_key_ids?: number[];
  ssh_user?: string;
  web_password?: string;
  /** Queue the start when no node has the cards now. */
  wait?: boolean;
}

export interface ComputeContainerStartRequest {
  gpu?: GPURequest;
  size?: Partial<ComputeContainerSize>;
  /** Queue the start when no node has the cards now. */
  wait?: boolean;
}

/** What else can be started when the cards asked for are taken (`start_options` of COMPUTE_CONTAINER_NO_FREE_CARDS). */
export interface StartOption {
  kind: "wait" | "fewer" | "other_model" | "cpu_only";
  model?: string;
  count?: number;
  ahead?: number;
}

export interface ComputeContainerOffer {
  vendor: string;
  model: string;
  memory_bytes: number;
  /** What each card brings along, and the most a request may ask for by card. */
  per_gpu: ComputeContainerSize;
  max_per_gpu: ComputeContainerSize;
  total: number;
  free: number;
  max_on_one_node: number;
  max_free_on_one_node: number;
  waiting: number;
  nodes: {
    uuid: string;
    name: string;
    /** How many cards the node's memory lasts for at per_gpu. */
    gpus_by_memory: number;
    gpus: { index: number; free: boolean }[];
  }[];
}

/** The cards a caller can ask for now, and what the site lets every container do. */
export interface ComputeContainerOffers {
  items: ComputeContainerOffer[];
  /** How many nodes could take a container now, with cards or without. */
  usable_nodes: number;
  /** The nodes a privileged container can have; null for who may not create one. Without host_access the platform's security settings forbid it. */
  privileged: { host_access: boolean; items: ComputeContainerOffer[]; usable_nodes: number } | null;
  /** The size of a container without cards. */
  cpu_only: ComputeContainerSize;
  max_cpu_only: ComputeContainerSize;
  public_ports: boolean;
  /** The longest an idle stop can be put off at a time. */
  max_keep_hours: number;
  /** What a new data volume gets unless the request says otherwise. */
  volume_limit_bytes: number;
  volume_hard_limit: boolean;
  images: OfficialImage[];
}

/** An image GPUWorks builds for containers. */
export interface OfficialImage {
  id: string;
  image: string;
  /** Its web interface starts only when the request has a web_password. */
  web_port?: number;
  /** What a create request without run_program gets. */
  run_program?: boolean;
  /** The only vendor whose cards its software uses. */
  vendor?: string;
}

export interface ComputeContainerPolicy {
  open: "none" | "all" | "label" | "list";
  label: string;
  nodes: string[];
  /** The nodes a privileged container may have. */
  privileged: { open: "none" | "label" | "list"; label: string; nodes: string[] };
  max_gpus: number;
  max_compute_containers: number;
  idle_hours: number;
  idle_notice_minutes: number;
  max_keep_hours: number;
  wait_hours: number;
  reserve_percent: number;
  cpu_millis_per_gpu: number;
  memory_percent_of_gpu: number;
  min_memory_bytes_per_gpu: number;
  max_size_percent: number;
  cpu_only_millis: number;
  cpu_only_memory_bytes: number;
  /** The most one person may keep; 0 is no limit. */
  max_volumes: number;
  max_saved_images: number;
  volume_limit_bytes: number;
  /** New data volumes cannot grow over their limit, unless the user says otherwise. */
  /** Where saved images are pushed to, "" for nowhere. */
  image_repository: string;
  volume_hard_limit: boolean;
  image_limit_bytes: number;
  volume_trash_hours: number;
  public_ports: boolean;
  network_mode: Exclude<NetworkMode, "site">;
  allow_networks: string[];
  deny_networks: string[];
  container_network: string;
  /** Set in every container whose user does not set the same name. */
  env: Record<string, string>;
  entry: ComputeContainerEntry;
  readonly entry_state: ComputeContainerEntryState;
  /** The host whose stored credential pushes to image_repository, spelled as credentials are; "" without one. */
  readonly image_repository_login_host: string;
}

/** The ways in from outside, as an administrator sets them. */
export interface ComputeContainerEntry {
  ssh_listen: string[];
  ssh_address: string;
  http_listen: string;
  http_address: string;
  tcp_listen: string;
  tcp_address: string;
}

/** What became of them on the server that answers. */
export interface ComputeContainerEntryState {
  /** The server's configuration file decides; the console cannot. */
  from_file: boolean;
  ssh: ComputeContainerDoorState | null;
  http: ComputeContainerDoorState | null;
  tcp: ComputeContainerDoorState | null;
  /** HTTP ports share the console's host name, and with it its cookies. */
  http_on_console_host: boolean;
  suggested_ssh_listen: string;
  suggested_http_listen: string;
  suggested_tcp_listen: string;
}

export interface ComputeContainerDoorState {
  host: string;
  port: string;
  listening: boolean;
  failures: { address: string; reason: "in_use" | "denied" | "not_local" | "failed"; message: string }[];
}

/** A change names only its fields; the rest stay as stored. */
export type ComputeContainerPolicyChange = Partial<Omit<ComputeContainerPolicy, "entry_state">>;

export interface SharedDirRequest {
  name: string;
  storage_id: number;
  path: string;
  read_only: boolean;
}

export interface SharedDir extends SharedDirRequest {
  id: number;
  storage: string;
}

export interface ComputeContainerQuota {
  max_gpus: number;
  max_compute_containers: number;
  /** The account has a quota of its own rather than the site's. */
  own: boolean;
  gpus: number;
  compute_containers: number;
}

export interface SSHKey {
  id: number;
  name: string;
  public_key: string;
  fingerprint: string;
  created_at: string;
}

const containers = "/api/v1/compute-containers";
const volumes = "/api/v1/compute-container-volumes";
const savedImages = "/api/v1/compute-container-images";
const sharedDirs = "/api/v1/compute-container-shared-dirs";
const one = (base: string, id: string | number) => `${base}/${encodeURIComponent(id)}`;
const quotaOf = (userID: number) => `/api/v1/users/${userID}/compute-container-quota`;

export const computeContainerApi = {
  list: (query: ListQuery) => getJSON<ListPage<ComputeContainer>>(`${containers}?${listQueryString(query)}`),
  get: (id: string) => getJSON<ComputeContainer>(one(containers, id)),
  offers: () => getJSON<ComputeContainerOffers>(`${containers}/offers`),
  create: (request: ComputeContainerCreateRequest) => sendJSON<ComputeContainer>("POST", containers, request),
  start: (id: string, request: ComputeContainerStartRequest = {}) => sendJSON<ComputeContainer>("POST", `${one(containers, id)}/start`, request),
  stop: (id: string) => sendJSON<ComputeContainer>("POST", `${one(containers, id)}/stop`),
  restart: (id: string) => sendJSON<ComputeContainer>("POST", `${one(containers, id)}/restart`),
  remove: (id: string) => sendJSON<void>("DELETE", one(containers, id)),
  saveImage: (id: string, name: string) => sendJSON<ComputeContainer>("POST", `${one(containers, id)}/images`, { name }),
  /** Answers the new container, on the other node. */
  move: (id: string, request: ComputeContainerMoveRequest) => sendJSON<ComputeContainer>("POST", `${one(containers, id)}/move`, request),
  keep: (id: string, hours: number) => sendJSON<ComputeContainer>("POST", `${one(containers, id)}/keep`, { hours }),
  addPort: (id: string, request: PortRequest) => sendJSON<ComputeContainer>("POST", `${one(containers, id)}/ports`, request),
  /** What the image runs by itself, as one shell line; empty when it runs nothing. */
  imageProgram: (image: string) => sendJSON<{ command: string }>("POST", `${containers}/image-program`, { image }),
  setNetwork: (id: string, network: ComputeContainerReach) => sendJSON<ComputeContainer>("PUT", `${one(containers, id)}/network`, network),
  /** Replaces the caller's own keys on the container; other accounts' stay. */
  setSSHKeys: (id: string, keys: number[]) => sendJSON<ComputeContainer>("PUT", `${one(containers, id)}/ssh-keys`, { ssh_key_ids: keys }),
  setPortVisibility: (id: string, port: number, change: { visibility: PortVisibility; password?: string }) =>
    sendJSON<ComputeContainer>("PATCH", `${one(containers, id)}/ports/${port}`, change),
  removePort: (id: string, port: number) => sendJSON<ComputeContainer>("DELETE", `${one(containers, id)}/ports/${port}`),
  openPort: (id: string, port: number) => sendJSON<{ url: string; ticket?: string }>("POST", `${one(containers, id)}/ports/${port}/open`),

  volumes: (mine = false) => getJSON<List<ComputeContainerVolume>>(`${volumes}${mine ? "?mine=true" : ""}`),
  createVolume: (request: { name: string; storage_id: number; limit_bytes?: number }) => sendJSON<ComputeContainerVolume>("POST", volumes, request),
  resizeVolume: (id: string, limitBytes: number) => sendJSON<ComputeContainerVolume>("PATCH", one(volumes, id), { limit_bytes: limitBytes }),
  /** Moves the volume to the trash; permanent erases its files at once. */
  removeVolume: (id: string, permanent = false) => sendJSON<ComputeContainerVolume>("DELETE", `${one(volumes, id)}${permanent ? "?permanent=true" : ""}`),
  restoreVolume: (id: string, name?: string) => sendJSON<ComputeContainerVolume>("POST", `${one(volumes, id)}/restore`, { name }),

  savedImages: (mine = false) => getJSON<List<ComputeContainerSavedImage>>(`${savedImages}${mine ? "?mine=true" : ""}`),
  removeSavedImage: (id: number) => sendJSON<void>("DELETE", one(savedImages, id)),
  pushSavedImage: (id: number) => sendJSON<void>("POST", `${one(savedImages, id)}/push`),

  policy: () => getJSON<ComputeContainerPolicy>("/api/v1/compute-container-policy"),
  setPolicy: (policy: ComputeContainerPolicyChange) => sendJSON<ComputeContainerPolicy>("PUT", "/api/v1/compute-container-policy", policy),
  sharedDirs: () => getJSON<List<SharedDir>>(sharedDirs),
  createSharedDir: (request: SharedDirRequest) => sendJSON<SharedDir>("POST", sharedDirs, request),
  updateSharedDir: (id: number, request: SharedDirRequest) => sendJSON<SharedDir>("PUT", one(sharedDirs, id), request),
  removeSharedDir: (id: number) => sendJSON<void>("DELETE", one(sharedDirs, id)),

  quota: (userID: number) => getJSON<ComputeContainerQuota>(quotaOf(userID)),
  setQuota: (userID: number, quota: Pick<ComputeContainerQuota, "max_gpus" | "max_compute_containers">) => sendJSON<ComputeContainerQuota>("PUT", quotaOf(userID), quota),
  resetQuota: (userID: number) => sendJSON<ComputeContainerQuota>("DELETE", quotaOf(userID)),

  sshKeys: () => getJSON<List<SSHKey>>("/api/v1/ssh-keys"),
  addSSHKey: (request: { name?: string; public_key: string }) => sendJSON<SSHKey>("POST", "/api/v1/ssh-keys", request),
  removeSSHKey: (id: number) => sendJSON<void>("DELETE", one("/api/v1/ssh-keys", id)),
};
