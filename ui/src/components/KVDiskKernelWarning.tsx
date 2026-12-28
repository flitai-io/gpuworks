import Alert02Icon from "@hugeicons/core-free-icons/Alert02Icon";
import { useTranslation } from "react-i18next";
import type { EngineProfile } from "../api";
import { kvDiskKernelShortfall } from "../kernelSupport";
import { createHugeIcon } from "../lib/huge-icon";
import { Tooltip } from "./ui/tooltip";

const WarningIcon = createHugeIcon(Alert02Icon);

// KVDiskKernelWarning marks a node whose kernel is below the KV disk tier's
// floor, which the engines state on /engines. Nothing is rendered when the node
// clears the floor or when its kernel string cannot be read, so the mark only
// ever appears on a node that really cannot run the tier.
export default function KVDiskKernelWarning({ kernel, engines }: { kernel?: string; engines?: readonly EngineProfile[] | null }) {
  const { t } = useTranslation("nodes");
  const shortfall = kvDiskKernelShortfall(kernel, engines);
  if (!shortfall) return null;
  const hint = t("detail.kvDiskKernelTooOld", { required: shortfall.required, current: shortfall.current });
  return (
    <Tooltip content={hint}>
      <span role="img" tabIndex={0} aria-label={hint} className="ml-1.5 inline-flex size-4 cursor-help items-center justify-center rounded-full align-middle text-fg-warning">
        <WarningIcon size={14} strokeWidth={2} aria-hidden="true" />
      </span>
    </Tooltip>
  );
}
