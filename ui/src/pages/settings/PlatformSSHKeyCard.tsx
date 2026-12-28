import CopyButton from "../../components/CopyButton";
import { HelpTip } from "../../ui-kit/HelpTip";
import { message } from "../../ui-kit/feedback";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { Notice } from "../../ui-kit/Notice";
import { Facts } from "../../ui-kit/Facts";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Spinner } from "../../ui-kit/Spinner";
import { Button } from "../../components/ui/button";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type PlatformSSHKey } from "../../api";
import { apiErrorText } from "../../apiError";
import { formatTime } from "../../i18n/datetime";
import SettingsSection from "./SettingsSection";

// PlatformSSHKeyCard shows the server's own SSH key: the public half nodes
// authorize, and the two ways to replace it.
export default function PlatformSSHKeyCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const [key, setKey] = useState<PlatformSSHKey | null>(null);
  const [loadError, setLoadError] = useState("");
  const [rotating, setRotating] = useState(false);
  const [importOpen, setImportOpen] = useState(false);
  const [importPEM, setImportPEM] = useState("");
  const [importing, setImporting] = useState(false);

  useEffect(() => {
    api.platformSSHKey()
      .then((value) => {
        setKey(value);
        setLoadError("");
      })
      .catch((error) => setLoadError(apiErrorText(tCommon, error)));
  }, [tCommon]);

  const rotate = async () => {
    setRotating(true);
    try {
      setKey(await api.rotatePlatformSSHKey());
      message.success(t("sshKey.rotated"));
    } catch (error) {
      message.error(t("sshKey.rotateFailed", { detail: apiErrorText(tCommon, error) }));
    } finally {
      setRotating(false);
    }
  };

  const importKey = async () => {
    setImporting(true);
    try {
      setKey(await api.importPlatformSSHKey(importPEM));
      setImportOpen(false);
      setImportPEM("");
      message.success(t("sshKey.imported"));
    } catch (error) {
      message.error(t("sshKey.importFailed", { detail: apiErrorText(tCommon, error) }));
    } finally {
      setImporting(false);
    }
  };

  return (
    <SettingsSection
      title={t("sshKey.title")}
      extra={
        <div className="flex items-center gap-2">
          <Button variant="secondary" onClick={() => setImportOpen(true)}>{t("sshKey.import")}</Button>
          <ConfirmPopover title={t("sshKey.rotateConfirm")} onConfirm={rotate} destructive
            trigger={<Button variant="destructive" loading={rotating}>{t("sshKey.rotate")}</Button>}>
            {t("sshKey.rotateWarning")}
          </ConfirmPopover>
        </div>
      }
    >
      <p className="text-fg-muted">{t("sshKey.description")} <HelpTip content={t("sshKey.descriptionHelp")} /></p>
      {loadError && <Notice tone="danger" title={t("sshKey.loadFailed", { detail: loadError })} />}
      {!loadError && !key && <Spinner label={tCommon("picker.loading")} />}
      {key && (
        <Facts columns={1}  items={[
          { key: "publicKey", label: t("sshKey.publicKey"), value: <><code className="break-all">{key.public_key}</code><CopyButton size="small" text={key.public_key} label={tCommon("copy.code")} /></> },
          { key: "fingerprint", label: t("sshKey.fingerprint"), value: <>{key.fingerprint}</> },
          { key: "createdAt", label: t("sshKey.createdAt"), value: <>{formatTime(key.created_at)}</> },
          { key: "authorizeCommand", label: t("sshKey.authorizeCommand"), value: <><code className="break-all">{key.authorize_command}</code><CopyButton size="small" text={key.authorize_command} label={tCommon("copy.code")} /></> },
        ]} />
      )}
      <Dialog open={importOpen} onOpenChange={(next) => { if (!importing) setImportOpen(next); }}>
        <DialogContent size="lg" closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={importing}>
          <DialogHeader><DialogTitle>{t("sshKey.importTitle")}</DialogTitle></DialogHeader>
          <p className="text-fg-muted">{t("sshKey.importHint")}</p>
          <AutoTextarea
            minRows={8} maxRows={8} spellCheck={false} autoComplete="off"
            value={importPEM}
            onChange={(event) => setImportPEM(event.target.value)}
            placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
            aria-label={t("sshKey.privateKey")}
          />
          <DialogFooter>
            <Button variant="ghost" disabled={importing} onClick={() => setImportOpen(false)}>{t("common.cancel")}</Button>
            <Button loading={importing} disabled={!importPEM.trim()} onClick={() => void importKey()}>{t("sshKey.import")}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </SettingsSection>
  );
}
