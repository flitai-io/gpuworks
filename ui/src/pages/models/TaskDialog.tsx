import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";

/** The last value there was: a dialog that closes because its subject is gone still says what it was about while it fades. */
export function useLast<T>(value: T | null): T | null {
  const [last, setLast] = useState(value);
  if (value !== null && value !== last) setLast(value);
  return value ?? last;
}

/**
 * The frame of a dialog that does one thing: a title, what it needs, cancel
 * and the button that does it. While that runs nothing closes the dialog.
 */
export function TaskDialog({ open, title, width = 520, busy = false, locked = busy, okText, cancelText, okDisabled = false, danger = false, onOk, onClose, children }: {
  open: boolean;
  title: ReactNode;
  width?: number;
  /** The button is at work. */
  busy?: boolean;
  /** The dialog cannot be closed; while busy, unless said otherwise. */
  locked?: boolean;
  okText: string;
  cancelText: string;
  okDisabled?: boolean;
  danger?: boolean;
  onOk: () => void;
  onClose: () => void;
  children: ReactNode;
}) {
  const { t } = useTranslation("common");
  return <Dialog open={open} onOpenChange={(next) => { if (!next && !locked) onClose(); }}>
    <DialogContent nestedBackdrop closeButtonLabel={t("actions.close")} closeButtonDisabled={locked} style={{ width: `min(${width}px, calc(100vw - 32px))` }} className="flex max-w-none flex-col">
      <DialogHeader className="shrink-0"><DialogTitle className="[overflow-wrap:anywhere]">{title}</DialogTitle></DialogHeader>
      <div className="-mx-1 flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-1 pb-1">{children}</div>
      <DialogFooter className="shrink-0">
        <Button variant="ghost" disabled={locked} onClick={onClose}>{cancelText}</Button>
        <Button variant={danger ? "destructive" : "primary"} loading={busy} disabled={okDisabled || busy} onClick={onOk}>{okText}</Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>;
}

/** A control under its name, outside a react-hook-form form. */
export function Labeled({ label, hint, children }: { label: ReactNode; hint?: ReactNode; children: ReactNode }) {
  return <div className="flex min-w-0 flex-col gap-1.5">
    <span className="text-body font-medium text-fg-default">{label}</span>
    {children}
    {hint != null && <span className="text-label text-fg-subtle">{hint}</span>}
  </div>;
}
