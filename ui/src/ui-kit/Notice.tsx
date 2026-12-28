import type { ComponentProps, ReactNode } from "react";
import { useIcon } from "../lib/icon-context";
import { createHugeIcon } from "../lib/huge-icon";
import Alert02Icon from "@hugeicons/core-free-icons/Alert02Icon";
import { Alert, AlertTitle, AlertDescription, AlertIcon, AlertAction, type AlertStatus } from "../components/ui/alert";

const WarningIcon = createHugeIcon(Alert02Icon);

/** Localized in-context feedback composed from the public Zeron alert parts. */
export function Notice({ tone = "info", title, children, action, ...alert }: Pick<ComponentProps<typeof Alert>, "className" | "role"> & { tone?: AlertStatus; title: ReactNode; children?: ReactNode; action?: ReactNode }) {
  const InfoIcon = useIcon("info");
  return <Alert status={tone} {...alert}>
    <AlertIcon>{tone === "danger" || tone === "warning" ? <WarningIcon size={16} /> : <InfoIcon size={16} />}</AlertIcon>
    <AlertTitle>{title}</AlertTitle>
    {children && <AlertDescription>{children}</AlertDescription>}
    {action && <AlertAction>{action}</AlertAction>}
  </Alert>;
}
