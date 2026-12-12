// Gateway routing (GET/PUT /api/v1/gateway-routing, GET
// /api/v1/deployments/{id}/routing, PUT /api/v1/instances/{uuid}/routing).
// Every bound, default, preset value and judgement comes from the server;
// the console shows and submits them.
import type { MonitorSeries } from "./monitor";

export interface RoutingSlowStart {
  enabled: boolean;
  window_seconds: number;
  initial_concurrency: number;
}

export type RoutingPresetName = "loose" | "standard" | "strict" | "custom";

export interface RoutingSlowReplica {
  enabled: boolean;
  preset: RoutingPresetName;
  // A preset's values are written out by the server.
  threshold: number;
  keep_percent: number;
}

export interface RoutingRules {
  slow_start: RoutingSlowStart;
  slow_replica: RoutingSlowReplica;
}

// A rule left out follows the platform's.
export interface RoutingOverride {
  slow_start?: RoutingSlowStart;
  slow_replica?: RoutingSlowReplica;
}

export interface RoutingRange {
  min: number;
  max: number;
  default: number;
}

export interface RoutingPreset {
  value: Exclude<RoutingPresetName, "custom">;
  threshold: number;
  keep_percent: number;
}

export interface RoutingDictionary {
  window_seconds: RoutingRange;
  initial_concurrency: RoutingRange;
  threshold: RoutingRange;
  keep_percent: RoutingRange;
  presets: RoutingPreset[];
  recovery_seconds: number;
  min_samples: number;
  // Bounds a replica's limit when its run slots are unknown.
  limit_max: number;
}

export interface RoutingOverrideRow {
  deployment_id: number;
  name: string;
  override: RoutingOverride;
}

export interface GatewayRoutingSettings {
  rules: RoutingRules;
  dictionary: RoutingDictionary;
  overrides: RoutingOverrideRow[];
}

export interface RoutingJudgement {
  deployment_id: number;
  deployment: string;
  instance_uuid: string;
  ttft_ms: number;
  median_ms: number;
  ratio: number;
  compared: boolean;
  slow: boolean;
  keep_percent: number;
}

export interface GatewayRoutingPreview {
  deployments: number;
  slow: RoutingJudgement[];
}

export interface DeploymentRoutingPreview {
  replicas: RoutingJudgement[];
}

export type RoutingSource = "platform" | "deployment";

export interface RoutingEffective extends RoutingRules {
  slow_start_source: RoutingSource;
  slow_replica_source: RoutingSource;
}

export type RoutingControlMode = "normal" | "limit" | "pause";

export interface RoutingControl {
  mode: RoutingControlMode;
  limit?: number;
}

export type RoutingReplicaState = "paused" | "cooling" | "slow_start" | "slow" | "limited" | "serving";

export interface RoutingReplica {
  instance_uuid: string;
  node_name: string;
  gpu_indexes: number[];
  state: RoutingReplicaState;
  // Percent of the deployment's routed requests over the last five
  // minutes; null before any sample.
  share_pct: number | null;
  inflight: number;
  run_slots: number;
  cap: number;
  load: number;
  slow_start_remaining_seconds: number;
  ttft_ms: number | null;
  ttft_samples: number;
  ttft_ratio: number | null;
  keep_percent: number;
  control: RoutingControl;
}

export type RoutingEventCode =
  | "ROUTING_SLOW_START_BEGAN"
  | "ROUTING_SLOW_REPLICA_DETECTED"
  | "ROUTING_SLOW_REPLICA_RECOVERED"
  | "ROUTING_CONTROL_CHANGED";

export interface RoutingEvent {
  time_ms: number;
  instance_uuid: string;
  code: RoutingEventCode | string;
  params: Record<string, unknown>;
}

export interface RoutingObservation {
  replicas: RoutingReplica[];
  // Each replica's percent of the routed requests per bucket;
  // labels.instance names it.
  share: MonitorSeries[];
  events: RoutingEvent[];
}

export interface DeploymentRouting {
  applicable: boolean;
  policy: string;
  rules?: RoutingEffective;
  override?: RoutingOverride;
  // The platform's rules, which a rule the deployment does not set follows.
  platform?: RoutingRules;
  observation?: RoutingObservation;
  dictionary?: RoutingDictionary;
}
