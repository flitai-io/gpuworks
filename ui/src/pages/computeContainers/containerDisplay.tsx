import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import type { ComputeContainer, ComputeContainerMove, ComputeContainerPull, ComputeContainerState } from "../../computeContainerApi";
import { productMessageText } from "../../apiError";
import { formatBytes } from "../../format";

/** Every state the list can be filtered by, in a container's own order. */
export const CONTAINER_STATES: ComputeContainerState[] = [
  "moving", "waiting", "pending", "pulling", "starting", "running", "stopping", "stopped", "failed", "snapshotting", "deleting",
];

const STATE_STATUS: Record<ComputeContainerState, "success" | "danger" | "info" | "neutral"> = {
  moving: "info", waiting: "info", pending: "info", pulling: "info", prepared: "info", starting: "info", running: "success",
  stopping: "info", stopped: "neutral", failed: "danger", snapshotting: "info", deleting: "info",
};

export function StateBadge({ state }: { state: ComputeContainerState }) {
  const { t } = useTranslation("computeContainers");
  return <Badge status={STATE_STATUS[state] ?? "neutral"}>{t(`state.${state}`, { defaultValue: state })}</Badge>;
}

export function PrivilegedBadge() {
  const { t } = useTranslation("computeContainers");
  return <Badge status="warning">{t("privileged.badge")}</Badge>;
}

export function cardsText(t: TFunction<"computeContainers">, gpu: ComputeContainer["gpu"]): string {
  return gpu.count === 0 ? t("cards.cpuOnly") : t("cards.model", { count: gpu.count, model: gpu.model });
}

export const cpuCores = (millis: number) => Math.round(millis / 100) / 10;

export function resourcesText(t: TFunction<"computeContainers">, cpuMillis: number, memoryBytes: number): string {
  return t("resources.value", { cpu: cpuCores(cpuMillis), memory: formatBytes(memoryBytes, { compact: true }) });
}

/** Downloaded bytes, out of about how many when that is known. */
function bytesText(t: TFunction<"computeContainers">, { bytes_done, bytes_total }: ComputeContainerPull): string {
  const done = formatBytes(bytes_done, { compact: true });
  return bytes_total ? t("move.of", { done, total: formatBytes(bytes_total, { compact: true }) }) : done;
}

/** How far the download of the image is; empty before its first byte. */
export function pullText(t: TFunction<"computeContainers">, pull: ComputeContainerPull): string {
  return pull.bytes_done > 0 ? bytesText(t, pull) : "";
}

/** How far the copy of another container's files is. */
export function moveText(t: TFunction<"computeContainers">, move: ComputeContainerMove): string {
  const { step } = move;
  if (step !== "system_disk" && step !== "volume") return t(step === "saving" ? "move.saving" : "move.queued");
  return t(`move.${step}`, { progress: bytesText(t, move) });
}

/** The server's failure or stop code in the reader's language, its English text when the code is unknown. */
export function codeText(tCommon: TFunction<"common">, code: string, message = ""): string {
  return productMessageText(tCommon as never, { code, message });
}
