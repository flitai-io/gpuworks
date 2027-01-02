import { useRef, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { usePolling, type CommunityCopy } from "../../api";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Spinner } from "../../ui-kit/Spinner";
import { Notice } from "../../ui-kit/Notice";
import CommunityDeployment from "../deploy/CommunityDeployment";
import { loadConfiguration } from "./CommunityConfiguration";

export function ActionDialog({ title, subtitle, onClose, busy, footer, children }: {
  title: string; subtitle: string; onClose: () => void; busy: boolean; footer?: ReactNode; children: ReactNode;
}) {
  const { t } = useTranslation("inferenceTemplates");
  const bodyRef = useRef<HTMLDivElement>(null);
  return <Dialog open onOpenChange={open => { if (!open && !busy) onClose(); }}>
    <DialogContent nestedBackdrop size="lg" initialFocus={bodyRef} closeButtonDisabled={busy} closeButtonLabel={t("flat.cancel")} className="flex max-h-[90dvh] max-w-3xl flex-col">
      <DialogHeader className="shrink-0 pr-8">
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription className="break-all">{subtitle} · {window.location.host}</DialogDescription>
      </DialogHeader>
      <div ref={bodyRef} tabIndex={-1} data-slot="dialog-body" className="min-h-0 flex-1 overflow-y-auto overscroll-contain pr-2 outline-none [overflow-wrap:anywhere]">
        <div className="grid gap-4">{children}</div>
      </div>
      {footer && <DialogFooter className="shrink-0 flex-wrap items-center justify-between">{footer}</DialogFooter>}
    </DialogContent>
  </Dialog>;
}

export function DeploymentStep({ copy, saved, setSaving, stageID }: {
  stageID?: string;
  copy: CommunityCopy; saved?: boolean; setSaving: (value: boolean) => void;
}) {
  const { t } = useTranslation("inferenceTemplates");
  const { loading, data, error, refetch } = usePolling(() => loadConfiguration(copy), 0);
  return <>
    {saved && <Notice title={t("flow.saved")} />}
    {loading ? <Spinner label={t("market.evaluating")} /> : error || !data ?
      <Notice role="alert" tone="danger" title={error?.message || t("market.changed")}
        action={<Button variant="secondary" onClick={() => void refetch()}>{t("flat.retry")}</Button>} /> :
      <CommunityDeployment {...data} stageID={stageID} embedded setSaving={setSaving} />}
  </>;
}
