import type { TFunction } from "i18next";
import type { ComputeContainerVolume } from "../../computeContainerApi";
import { formatBytes } from "../../format";

export function usageText(t: TFunction<"computeContainers">, volume: ComputeContainerVolume): string {
  const used = volume.used_bytes === null ? t("volumes.unknown") : formatBytes(volume.used_bytes);
  return volume.limit_bytes === 0 ? t("volumes.noLimit", { used }) : t("volumes.usage", { used, limit: formatBytes(volume.limit_bytes) });
}

export const GIB = 1024 ** 3;
