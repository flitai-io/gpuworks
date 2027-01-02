import { useTranslation } from "react-i18next";
import { Button } from "../ui/button";
import { Notice } from "../../ui-kit/Notice";
import { message } from "../../ui-kit/feedback";
import { saveBlob } from "../../apiFiles";
import { copyText } from "../../clipboard";

/**
 * RecoveryCodesPanel displays newly generated one-time recovery codes once
 * (after TOTP enrollment or regeneration) with copy and download actions.
 */
export default function RecoveryCodesPanel({ codes, doneLabel, onDone }: {
  codes: string[];
  doneLabel?: string;
  onDone: () => void;
}) {
  const { t } = useTranslation("auth");
  const joined = codes.join("\n");

  async function copyAll() {
    if (await copyText(joined)) message.success(t("mfa.recovery.copied"));
    else message.error(t("mfa.recovery.copyFailed"));
  }

  function downloadAll() {
    const blob = new Blob([`${joined}\n`], { type: "text/plain;charset=utf-8" });
    saveBlob(blob, "gpuworks-recovery-codes.txt");
  }

  return (
    <div className="flex flex-col gap-3" data-testid="mfa-recovery-codes">
      <Notice tone="warning" title={t("mfa.recovery.onceTitle")}>
        {t("mfa.recovery.onceBody")}
      </Notice>
      <ul className="grid grid-cols-2 gap-2 rounded border border-border-subtle bg-surface-raised p-3 font-mono text-body">
        {codes.map((code) => (
          <li key={code} className="select-all text-center tracking-wider text-fg-default">{code}</li>
        ))}
      </ul>
      <div className="flex flex-wrap items-center gap-2">
        <Button type="button" variant="secondary" size="sm" onClick={() => void copyAll()}>{t("mfa.recovery.copyAll")}</Button>
        <Button type="button" variant="secondary" size="sm" onClick={downloadAll}>{t("mfa.recovery.download")}</Button>
      </div>
      <Button type="button" variant="primary" size="md" className="w-full" onClick={onDone}>
        {doneLabel ?? t("mfa.recovery.savedContinue")}
      </Button>
    </div>
  );
}
