import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { type TerminalGuardChallenge } from "../terminal";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "./ui/dialog";
import { Field, FieldLabel } from "./ui/field";
import { Input } from "./ui/input";
import { Notice } from "../ui-kit/Notice";

interface Props {
  challenge: TerminalGuardChallenge | null;
  error: string;
  submitting: boolean;
  onVerify: (challengeID: string, creds: { password?: string; totpCode?: string }) => void;
  onCancel: (challengeID: string) => void;
}

export default function TerminalGuardDialog({ challenge, error, submitting, onVerify, onCancel }: Props) {
  const { t } = useTranslation("nodes");
  const { t: tCommon } = useTranslation("common");
  const { t: tSettings } = useTranslation("settings");
  const [password, setPassword] = useState("");
  const [totpCode, setTotpCode] = useState("");

  useEffect(() => {
    setPassword("");
    setTotpCode("");
  }, [challenge?.challenge_id]);

  if (!challenge) return null;

  const needPassword = challenge.methods.includes("password");
  const needTOTP = challenge.methods.includes("totp");
  const missing = challenge.missing_factor;

  const missingNotice = missing === "totp"
    ? t("terminalView.guard.missingTOTP")
    : missing === "password"
      ? t("terminalView.guard.missingPassword")
      : "";

  const canSubmit = !missing
    && (!needPassword || password.length > 0)
    && (!needTOTP || totpCode.trim().length > 0);

  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    if (!canSubmit || submitting) return;
    onVerify(challenge.challenge_id, {
      password: needPassword ? password : undefined,
      totpCode: needTOTP ? totpCode.trim() : undefined,
    });
  };

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !submitting) onCancel(challenge.challenge_id); }}>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")}>
        <DialogHeader>
          <DialogTitle>{t("terminalView.guard.title")}</DialogTitle>
        </DialogHeader>
        <form onSubmit={submit} className="flex flex-col gap-4">
          <p className="text-sm text-fg-muted">{t("terminalView.guard.description")}</p>
          <div className="rounded-md border border-border-subtle bg-surface-base p-3 font-mono text-xs break-all text-fg-default">
            {challenge.preview}
          </div>
          {challenge.reasons.length > 0 && (
            <div className="flex flex-wrap gap-1.5">
              {challenge.reasons.map((code) => (
                <Badge key={code} status="warning">
                  {t(`terminalView.guard.reasons.${code}`, { defaultValue: code })}
                </Badge>
              ))}
            </div>
          )}
          {missingNotice && <Notice tone="warning" title={missingNotice} />}
          {error && <Notice tone="danger" title={error} />}
          {needPassword && !missing && (
            <Field>
              <FieldLabel htmlFor="terminal-guard-password">{tSettings("stepUp.password")}</FieldLabel>
              <Input
                id="terminal-guard-password"
                type="password"
                autoComplete="current-password"
                autoFocus
                value={password}
                onChange={(e) => setPassword(e.target.value)}
              />
            </Field>
          )}
          {needTOTP && !missing && (
            <Field>
              <FieldLabel htmlFor="terminal-guard-totp">{tSettings("stepUp.totpCode")}</FieldLabel>
              <Input
                id="terminal-guard-totp"
                type="text"
                inputMode="numeric"
                autoComplete="one-time-code"
                autoFocus={!needPassword}
                placeholder="123456"
                value={totpCode}
                onChange={(e) => setTotpCode(e.target.value)}
              />
            </Field>
          )}
          <DialogFooter>
            <Button type="button" variant="secondary" disabled={submitting} onClick={() => onCancel(challenge.challenge_id)}>
              {t("terminalView.guard.cancel")}
            </Button>
            <Button type="submit" loading={submitting} disabled={!canSubmit}>
              {t("terminalView.guard.confirm")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
