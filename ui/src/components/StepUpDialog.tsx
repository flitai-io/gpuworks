import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { apiErrorText, apiResponseError } from "../apiError";
import { onStepUpChallenge, type StepUpChallenge } from "../stepUp";
import { Button } from "./ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "./ui/dialog";
import { Field, FieldLabel } from "./ui/field";
import { Input } from "./ui/input";
import { Notice } from "../ui-kit/Notice";

export default function StepUpDialog() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const [challenge, setChallenge] = useState<StepUpChallenge | null>(null);
  const [password, setPassword] = useState("");
  const [totpCode, setTotpCode] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => onStepUpChallenge((next) => {
    setChallenge(next);
    setPassword("");
    setTotpCode("");
    setError("");
    setSubmitting(false);
  }), []);

  if (!challenge) return null;

  const needPassword = challenge.methods.includes("password");
  const needTOTP = challenge.methods.includes("totp");

  const cancel = () => {
    if (submitting) return;
    challenge.resolve(false);
  };

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError("");
    setSubmitting(true);
    try {
      const body: Record<string, string> = {};
      if (needPassword) body.password = password;
      if (needTOTP) body.totp_code = totpCode.trim();
      const res = await fetch("/api/v1/auth/step-up", {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      if (!res.ok) {
        const err = await apiResponseError(res, `/api/v1/auth/step-up: ${res.status}`);
        setError(apiErrorText(tCommon, err));
        return;
      }
      challenge.resolve(true);
    } catch (err) {
      setError(apiErrorText(tCommon, err));
    } finally {
      setSubmitting(false);
    }
  };

  const canSubmit = (!needPassword || password.length > 0) && (!needTOTP || totpCode.trim().length > 0);

  return (
    <Dialog open onOpenChange={(open) => { if (!open) cancel(); }}>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")}>
        <DialogHeader>
          <DialogTitle>{t("stepUp.title")}</DialogTitle>
        </DialogHeader>
        <form onSubmit={(e) => void submit(e)} className="flex flex-col gap-4">
          <p className="text-sm text-fg-muted">{t("stepUp.description")}</p>
          {error && <Notice tone="danger" title={error} />}
          {needPassword && (
            <Field>
              <FieldLabel htmlFor="step-up-password">{t("stepUp.password")}</FieldLabel>
              <Input
                id="step-up-password"
                type="password"
                autoComplete="current-password"
                autoFocus
                value={password}
                onChange={(e) => setPassword(e.target.value)}
              />
            </Field>
          )}
          {needTOTP && (
            <Field>
              <FieldLabel htmlFor="step-up-totp">{t("stepUp.totpCode")}</FieldLabel>
              <Input
                id="step-up-totp"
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
            <Button type="button" variant="secondary" disabled={submitting} onClick={cancel}>
              {t("common.cancel")}
            </Button>
            <Button type="submit" loading={submitting} disabled={!canSubmit}>
              {t("stepUp.confirm")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
