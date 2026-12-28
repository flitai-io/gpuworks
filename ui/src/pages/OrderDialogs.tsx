import { useState, type ReactNode } from "react";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../components/ui/dialog";
import { Alert } from "../pages/DeploymentControls";
import { Button } from "../components/ui/button";
import { useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { useOrder } from "./useOrder";
import DeploymentDetailNotice from "./DeploymentDetailNotice";

// ConfirmOrderModal asks before an order that takes something down (a
// restart of the deployment or of one replica). It stays open while the order
// is on its way and shows the server's refusal inside it; on success it
// closes and reports done.
export function ConfirmOrderModal({ open, title, okText, danger, failKey, order, onClose, onDone, children }: {
  open: boolean;
  title: string;
  okText: string;
  danger?: boolean;
  // failKey is the deployments message for a refusal, with {{detail}}.
  failKey: string;
  order: () => Promise<unknown>;
  onClose: () => void;
  onDone: () => void;
  children: ReactNode;
}) {
  const { t } = useTranslation("deployments");
  const { busy, run } = useOrder();
  const [failure, setFailure] = useState<string | null>(null);
  const confirm = async () => {
    if (busy) return;
    setFailure(null);
    const refused = await run(order);
    if (refused !== null) {
      setFailure(t(failKey, { detail: refused }));
      return;
    }
    onClose();
    onDone();
  };
  const cancel = () => {
    if (busy) return;
    setFailure(null);
    onClose();
  };
  return (
    <Dialog open={open} disablePointerDismissal={busy} onOpenChange={(next, event) => {
      if (!next && busy) event.cancel();
      else if (!next) cancel();
    }}>
      <DialogContent nestedBackdrop closeButtonLabel={t("common:actions.close")} closeButtonDisabled={busy}>
        <DialogHeader><DialogTitle>{title}</DialogTitle></DialogHeader>
        {children}
        {failure && <Alert style={{ marginTop: 12 }} type="error" showIcon message={failure} />}
        <DialogFooter>
          <Button variant="tertiary" disabled={busy} onClick={cancel}>{t("detail.cancel")}</Button>
          <Button variant={danger ? "destructive" : "primary"} loading={busy} onClick={() => void confirm()}>{okText}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// UnitRetryAlert is a replica's give-up notice: what gave up and why, and a
// Retry that gives it its budget back without touching the other replicas
// (ADR 0029). A refused retry is shown on the notice itself.
// With editHref it also offers to fix the cause: the deployment's edit page,
// where the launch parameters can be changed and the retry follows from saving.
export function UnitRetryAlert({ message, retry, onDone, editHref }: { message: string; retry: () => Promise<unknown>; onDone: () => void; editHref?: string }) {
  const { t } = useTranslation("deployments");
  const navigate = useNavigate();
  const { busy, run } = useOrder();
  const [failure, setFailure] = useState<string | null>(null);
  const onRetry = async () => {
    setFailure(null);
    const refused = await run(retry);
    if (refused !== null) setFailure(refused);
    else onDone();
  };
  return (
    <DeploymentDetailNotice
      type="error"
      message={message}
      description={failure ? t("detail.retry.failed", { detail: failure }) : undefined}
      action={
        <>
          {editHref && (
            <Button variant="tertiary" size="sm" onClick={() => navigate(editHref)}>
              {t("detail.retry.editAndRetry")}
            </Button>
          )}
          <Button variant="tertiary" size="sm" loading={busy} onClick={() => void onRetry()}>
            {t("detail.retry.action")}
          </Button>
        </>
      }
    />
  );
}
