import type { BadgeProps } from "../../components/ui/badge";
import type { MonitorService, MonitorStateCount } from "../../api";

export const STATE_BADGE: Record<MonitorService["state"], Pick<BadgeProps, "color" | "status">> = {
  running: { status: "success" },
  offline: { status: "warning" },
  starting: { status: "info" },
  stopped: { status: "neutral" },
  failed: { status: "danger" },
  asleep: { color: "purple" },
};

/** The states offered as choices, by the state summary and the state column alike: those with services, plus any picked. */
export function offeredStates(counts: MonitorStateCount[], selected: string[]): MonitorStateCount[] {
  return counts.filter((item) => item.count > 0 || selected.includes(item.state));
}
