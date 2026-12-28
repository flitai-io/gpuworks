import { TableAction } from "@/components/resourceTable/TableAction";
import { useRef, useState, type ReactNode } from "react";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import type { HugeIconComponent } from "../../lib/huge-icon";

/**
 * A row's action as an icon button that a tooltip names. With `confirm` it
 * asks first. While what it started runs it shows so and takes no second press.
 */
export function IconAction({ label, tip = label, icon: Icon, danger = false, confirm, onAction }: {
  label: string;
  tip?: string;
  icon: HugeIconComponent;
  danger?: boolean;
  confirm?: { title: ReactNode; description?: ReactNode; confirmText: string; cancelText: string; destructive?: boolean };
  onAction: () => unknown;
}) {
  const [pending, setPending] = useState(false);
  const running = useRef(false);
  const run = async () => {
    if (running.current) return;
    running.current = true;
    setPending(true);
    try { await onAction(); } finally { running.current = false; setPending(false); }
  };
  const button = <TableAction icon={Icon} label={label} hint={tip} danger={danger} loading={!confirm && pending}
    disabled={!confirm && pending} onClick={confirm ? undefined : () => void run()} />;
  return confirm
    ? <ConfirmPopover title={confirm.title} confirmText={confirm.confirmText} cancelText={confirm.cancelText} destructive={confirm.destructive} onConfirm={run} trigger={button}>
      {confirm.description != null && <div className="text-label text-fg-muted [overflow-wrap:anywhere]">{confirm.description}</div>}
    </ConfirmPopover>
    : button;
}
