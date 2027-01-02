import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "../ui/dialog";
import { Notice } from "../../ui-kit/Notice";
import { message } from "../../ui-kit/feedback";
import { api, type MFAStatus } from "../../api";
import { apiErrorText } from "../../apiError";
import MFAMethodRow from "./MFAMethodRow";
import RecoveryCodesPanel from "./RecoveryCodesPanel";

/**
 * MFAModal lists every second-factor method the server offers, with the
 * caller's state and the actions the server allows, and lets them turn a
 * method on or off. onChanged runs after either, so the caller can read the
 * account (/auth/me) again.
 */
export default function MFAModal({ open, onClose, onChanged }: { open: boolean; onClose: () => void; onChanged: () => void }) {
  const { t } = useTranslation("auth");
  const { t: tCommon } = useTranslation("common");
  const [status, setStatus] = useState<MFAStatus | null>(null);
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const openRef = useRef(open);
  openRef.current = open;

  useEffect(() => {
    if (!open) {
      setStatus(null);
      setRecoveryCodes(null);
      setError("");
      return;
    }
    let alive = true;
    setStatus(null);
    setRecoveryCodes(null);
    setError("");
    api.mfaStatus()
      .then((next) => {
        if (!alive) return;
        const { recovery_codes: _, ...clean } = next;
        setStatus(clean);
      })
      .catch((err: unknown) => { if (alive) setError(apiErrorText(tCommon, err)); });
    return () => { alive = false; };
  }, [open, attempt, tCommon]);

  const reload = () => setAttempt((n) => n + 1);

  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) { setRecoveryCodes(null); setStatus(null); onClose(); } }} disablePointerDismissal>
      <DialogContent className="flex flex-col" closeButtonLabel={tCommon("actions.close")} style={{ width: "min(480px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }}>
        <DialogHeader>
          <DialogTitle>{t("mfa.title")}</DialogTitle>
          <DialogDescription>{t("mfa.description")}</DialogDescription>
        </DialogHeader>
        <div className="flex min-h-0 flex-col gap-3 overflow-y-auto">
          {error && (
            <Notice tone="danger" title={t("mfa.loadFailed")} action={<Button variant="tertiary" size="sm" onClick={reload}>{tCommon("actions.retry")}</Button>}>
              {error}
            </Notice>
          )}
          {recoveryCodes && (
            <RecoveryCodesPanel codes={recoveryCodes} onDone={() => setRecoveryCodes(null)} />
          )}
          {!recoveryCodes && !error && !status && <p role="status" className="text-body text-fg-muted">{t("mfa.loading")}</p>}
          {!recoveryCodes && status && status.methods.length === 0 && <p className="text-body text-fg-muted">{t("mfa.empty")}</p>}
          {!recoveryCodes && status?.required_by_policy && (
            <Notice tone="info" title={t("mfa.requiredByPolicyNotice")} />
          )}
          {!recoveryCodes && status?.methods.map((method) => (
            <MFAMethodRow
              key={method.method}
              status={method}
              requiredByPolicy={Boolean(status.required_by_policy)}
              onStale={reload}
              onChanged={(next, kind) => {
                const { recovery_codes: codes, ...clean } = next;
                if (openRef.current) {
                  setStatus(clean);
                  if (codes && codes.length > 0) {
                    setRecoveryCodes(codes);
                  }
                }
                const key = kind === "enabled" ? "mfa.enabledDone" : kind === "regenerated" ? "mfa.recovery.regeneratedDone" : "mfa.disabledDone";
                message.success(t(key));
                onChanged();
              }}
            />
          ))}
        </div>
      </DialogContent>
    </Dialog>
  );
}
