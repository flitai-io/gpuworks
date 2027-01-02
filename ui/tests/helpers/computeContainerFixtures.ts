import type { ComputeContainer, ComputeContainerOffer, ComputeContainerOffers, ComputeContainerPolicy, ComputeContainerSavedImage, ComputeContainerSSHKey, ComputeContainerVolume, SSHKey } from "../../src/computeContainerApi.ts";

/** Wire shapes of internal/server/api/dto/compute_containers.go. */
export function volume(overrides: Partial<ComputeContainerVolume> = {}): ComputeContainerVolume {
  return {
    id: "vol-0123456789ab", name: "workspace", owner_id: 3, owner: "alice", storage_id: 2, storage: "nas", shared: true, together: true,
    node_uuid: "", node: "", limit_bytes: 100 * 1024 ** 3, used_bytes: 10 * 1024 ** 3, measured_at: "2026-12-20T08:00:00Z",
    enforced: true, min_limit_bytes: 0, compute_container_id: "", state: "active", purge_at: null, actions: ["resize", "delete"],
    created_at: "2026-12-01T08:00:00Z", ...overrides,
  };
}

export const savedImage = (overrides: Partial<ComputeContainerSavedImage> = {}): ComputeContainerSavedImage => ({
  id: 41, name: "torch-ready", image: "gpuworks.local/cc:torch-ready", owner_id: 3, owner: "alice", compute_container_id: "cc-0123456789ab",
  node_uuid: "node-1", node: "gpu-01", size_bytes: 12 * 1024 ** 3, in_use: false, deleting: false, registry_image: "", push_state: "", push_message: "", actions: ["delete"], created_at: "2026-12-21T08:00:00Z", ...overrides,
});

/** sshKey() as a container lists it. */
export const containerKey = (overrides: Partial<ComputeContainerSSHKey> = {}): ComputeContainerSSHKey => ({
  id: 7, name: "laptop", fingerprint: "SHA256:abcdefgh", owner_id: 3, owner: "alice", ...overrides,
});

export function container(overrides: Partial<ComputeContainer> = {}): ComputeContainer {
  return {
    id: "cc-0123456789ab", name: "train-a", owner_id: 3, owner: "alice", state: "running", node_uuid: "node-1", node: "gpu-01",
    image: "gpuworks/gpuworks-runner:cuda13.0-vllm0.31.0-r1", template: "", privileged: false,
    gpu: { vendor: "nvidia", model: "RTX 4090", count: 2, indexes: [0, 1] },
    cpu_millis: 16000, memory_bytes: 64 * 1024 ** 3, volume: volume({ compute_container_id: "cc-0123456789ab", actions: ["resize"] }),
    mounts: [], ports: [{ port: 8888, name: "jupyter", protocol: "http", visibility: "private", url: "https://8888-cc-0123456789ab.apps.example.test/", address: "" }],
    snapshot: null, pull: null, move: null, ssh_keys: [containerKey()], network: { mode: "site", allow_networks: [], deny_networks: [] }, ssh_gateway: true, ssh_command: "ssh -J gw@gateway.example.test:2222 root@cc-0123456789ab", ssh_config: "Host cc-0123456789ab\n  HostName cc-0123456789ab\n  User root\n  ProxyJump gw@gateway.example.test:2222",
    system_disk_bytes: 5 * 1024 ** 3, unisolated: false, limits_hidden: "", program_exit_code: null, queue_ahead: null, wait_deadline: null, idle_since: null, idle_stop_at: null,
    idle_stop_soon: false, actions: ["stop", "restart", "delete", "save_image", "edit_ports", "keep", "connect", "logs", "open_port", "edit_ssh_keys"],
    created_at: "2026-12-20T08:00:00Z", started_at: "2026-12-20T08:01:00Z", stopped_at: null, ...overrides,
  };
}

export function offer(overrides: Partial<ComputeContainerOffer> = {}): ComputeContainerOffer {
  return {
    vendor: "nvidia", model: "RTX 4090", memory_bytes: 24 * 1024 ** 3, per_gpu: { cpu_millis: 8000, memory_bytes: 32 * 1024 ** 3 }, max_per_gpu: { cpu_millis: 16000, memory_bytes: 64 * 1024 ** 3 }, total: 8, free: 3, max_on_one_node: 4, max_free_on_one_node: 2, waiting: 0,
    nodes: [{ uuid: "node-1", name: "gpu-01", gpus_by_memory: 2, gpus: [{ index: 0, free: true }, { index: 1, free: false }] }],
    ...overrides,
  };
}

export const offers = (overrides: Partial<ComputeContainerOffers> = {}): ComputeContainerOffers => ({
  items: [offer()], usable_nodes: 1, privileged: null, cpu_only: { cpu_millis: 2000, memory_bytes: 8 * 1024 ** 3 }, max_cpu_only: { cpu_millis: 4000, memory_bytes: 16 * 1024 ** 3 }, public_ports: true, max_keep_hours: 24, volume_limit_bytes: 200 * 1024 ** 3, volume_hard_limit: true,
  images: [{ id: "torch", image: "gpuworks/cc:torch", web_port: 8888, run_program: true, vendor: "nvidia" }, { id: "code", image: "gpuworks/cc:code", web_port: 8080, run_program: true }, { id: "ssh", image: "gpuworks/cc:ssh" }], ...overrides,
});

export const sshKey = (overrides: Partial<SSHKey> = {}): SSHKey => ({
  id: 7, name: "laptop", public_key: "ssh-ed25519 AAAAC3Nza laptop", fingerprint: "SHA256:abcdefgh", created_at: "2026-12-02T08:00:00Z", ...overrides,
});

export const policy = (overrides: Partial<ComputeContainerPolicy> = {}): ComputeContainerPolicy => ({
  open: "none", label: "", nodes: [], privileged: { open: "none", label: "", nodes: [] }, max_gpus: 4, max_compute_containers: 5, idle_hours: 8, idle_notice_minutes: 30, max_keep_hours: 72, wait_hours: 24,
  reserve_percent: 10, cpu_millis_per_gpu: 8000, memory_percent_of_gpu: 100, min_memory_bytes_per_gpu: 32 * 1024 ** 3, max_size_percent: 200, cpu_only_millis: 2000, cpu_only_memory_bytes: 8 * 1024 ** 3,
  max_volumes: 10, max_saved_images: 10, image_repository: "", volume_limit_bytes: 200 * 1024 ** 3, volume_hard_limit: true, image_limit_bytes: 50 * 1024 ** 3, volume_trash_hours: 72, public_ports: true, network_mode: "open", allow_networks: [], deny_networks: [], container_network: "100.96.0.0/16", env: {},
  entry: { ssh_listen: [], ssh_address: "", http_listen: "", http_address: "", tcp_listen: "", tcp_address: "" },
  entry_state: { from_file: false, ssh: null, http: null, tcp: null, http_on_console_host: false, suggested_ssh_listen: "0.0.0.0:2222", suggested_http_listen: "0.0.0.0:20000-20099", suggested_tcp_listen: "0.0.0.0:21000-21099" },
  image_repository_login_host: "",
  ...overrides,
});
