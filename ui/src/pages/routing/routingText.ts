import type { TFunction } from "i18next";

import type { BadgeStatus } from "../../components/ui/badge-colors";
import type { RoutingEffective, RoutingEvent, RoutingReplica, RoutingReplicaState } from "../../api";

/**
 * Wording of what the gateway does with a replica: its state, the line
 * under it, why it is in it, and the routing events. Every figure comes from
 * the server (dto.RoutingReplica, RoutingEffective); this only words them.
 */

// A replica's state as a badge tone: only a paused or cooling replica is
// not serving; a slow one serves less.
export const routingStateTone: Record<RoutingReplicaState, BadgeStatus> = {
  paused: "neutral",
  cooling: "danger",
  slow_start: "info",
  slow: "warning",
  limited: "info",
  serving: "success",
};

export function routingStateLabel(t: TFunction<"routing">, r: RoutingReplica): string {
  return t(`state.${r.state}`, { keep: r.keep_percent, limit: r.control.limit ?? r.cap });
}

export function routingStateDetail(t: TFunction<"routing">, r: RoutingReplica): string {
  switch (r.state) {
    case "paused":
      return t("detail.paused", { inflight: r.inflight });
    case "cooling":
      return t("detail.cooling");
    case "slow_start":
      return r.cap > 0
        ? t("detail.slowStartCap", { seconds: r.slow_start_remaining_seconds, cap: r.cap })
        : t("detail.slowStart", { seconds: r.slow_start_remaining_seconds });
    case "slow":
      return t("detail.slow", { ratio: r.ttft_ratio ?? "—" });
    case "limited":
      return r.run_slots > 0 ? t("detail.limited", { slots: r.run_slots }) : t("detail.limitedNoSlots");
    default:
      return t("detail.serving");
  }
}

export function routingStateWhy(t: TFunction<"routing">, r: RoutingReplica, rules: RoutingEffective | undefined, recoverySeconds: number): string {
  return t(`why.${r.state}Help`, {
    inflight: r.inflight,
    window: rules?.slow_start.window_seconds ?? "",
    initial: rules?.slow_start.initial_concurrency ?? "",
    seconds: r.slow_start_remaining_seconds,
    ttft: r.ttft_ms ?? "—",
    ratio: r.ttft_ratio ?? "—",
    threshold: rules?.slow_replica.threshold ?? "",
    keep: r.keep_percent,
    recovery: recoverySeconds,
    limit: r.control.limit ?? r.cap,
    load: r.load,
  });
}

// replicaName is how a replica is named in the routing views: its node, and
// the short instance id when the node is not known.
export function replicaName(r: Pick<RoutingReplica, "node_name" | "instance_uuid">): string {
  return r.node_name || r.instance_uuid.slice(0, 8);
}

export const routingEventCodes = [
  "ROUTING_SLOW_START_BEGAN",
  "ROUTING_SLOW_REPLICA_DETECTED",
  "ROUTING_SLOW_REPLICA_RECOVERED",
  "ROUTING_CONTROL_CHANGED",
] as const;

const knownRoutingEvents = new Set<string>(routingEventCodes);

export function isRoutingEvent(code: string): boolean {
  return knownRoutingEvents.has(code);
}

/** Word one routing event; node names the replica it is about. */
export function routingEventText(t: TFunction<"routing">, event: Pick<RoutingEvent, "code" | "params">, node: string): string {
  const p = event.params ?? {};
  const str = (key: string) => (p[key] === undefined || p[key] === null ? "" : String(p[key]));
  const values = { ...p, node, user: str("user") || "—" };
  switch (event.code) {
    case "ROUTING_SLOW_REPLICA_RECOVERED": {
      const reason = str("reason");
      return reason === "no_samples" || reason === "rule_off"
        ? t(`events.ROUTING_SLOW_REPLICA_RECOVERED_${reason}`, values)
        : t("events.ROUTING_SLOW_REPLICA_RECOVERED", values);
    }
    case "ROUTING_CONTROL_CHANGED": {
      const mode = str("mode");
      if (mode === "limit" || mode === "pause" || mode === "normal") return t(`events.ROUTING_CONTROL_CHANGED_${mode}`, values);
      return t("events.unknown", { code: event.code, node });
    }
    case "ROUTING_SLOW_START_BEGAN":
    case "ROUTING_SLOW_REPLICA_DETECTED":
      return t(`events.${event.code}`, values);
    default:
      return t("events.unknown", { code: event.code, node });
  }
}
