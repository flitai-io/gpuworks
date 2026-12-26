import { useTranslation } from "react-i18next";
import CopyButton from "../../components/CopyButton";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Notice } from "../../ui-kit/Notice";

/** SecretModal shows a just-created key or token, the only time it is shown. */
export default function SecretModal({ secret, onClose }: { secret: string | null; onClose: () => void }) {
  const { t } = useTranslation("apikeys");
  return (
    <Dialog open={!!secret} onOpenChange={(next) => { if (!next) onClose(); }}>
      <DialogContent size="lg" closeButtonLabel={t("actions.close")}>
        <DialogHeader><DialogTitle>{t("secret.title")}</DialogTitle></DialogHeader>
        <Notice tone="warning" title={t("secret.warning")} />
        <div className="mt-3 flex items-start gap-2 rounded-lg bg-surface-raised p-3">
          {/* Selecting the text selects the whole of it: half a token is no token. */}
          <code className="min-w-0 flex-1 select-all break-all font-mono text-body text-fg-default">{secret}</code>
          {secret && <CopyButton size="small" text={secret} label={t("secret.copy")} success={t("secret.copied")} />}
        </div>
        <DialogFooter>
          <Button variant="ghost" onClick={onClose}>{t("actions.close")}</Button>
          <Button variant="primary" onClick={onClose}>{t("secret.saved")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
