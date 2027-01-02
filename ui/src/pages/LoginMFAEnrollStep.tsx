import { useEffect, useRef, useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";
import { zodResolver } from "@hookform/resolvers/zod";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { FormField } from "../ui-kit/form/FormField";
import { formSubmit } from "../ui-kit/form/submit";
import { Notice } from "../ui-kit/Notice";
import { message } from "../ui-kit/feedback";
import type { TOTPEnrollment } from "../api";
import { copyText } from "../clipboard";
import OTPAuthQRCode from "../components/mfa/OTPAuthQRCode";
import RecoveryCodesPanel from "../components/mfa/RecoveryCodesPanel";
import type { MFAChallenge } from "./LoginMFAStep";
import { responseCode, throttledText } from "./loginErrors";

type Values = { code: string };
type StartErrorKind = "" | "MFA_UNAVAILABLE" | "USER_DISABLED" | "ACCOUNT_LOCKED" | "TENANT_DISABLED" | "startFailed";

/**
 * Forced TOTP enrollment during sign-in when the platform policy requires MFA
 * for high-sensitivity accounts and the user has not enrolled yet (ADR 0160).
 * No session exists until the first TOTP code is verified; after confirmation,
 * the newly issued one-time recovery codes are displayed before entering the console.
 */
export default function LoginMFAEnrollStep({ challenge, tenant, onLogin, onBack, onExpired }: {
  challenge: MFAChallenge;
  tenant?: string;
  onLogin: () => void;
  onBack: () => void;
  onExpired: (message: string) => void;
}) {
  const { t } = useTranslation("auth");
  const { t: tCommon } = useTranslation("common");
  const schema = z.object({ code: z.string().trim().min(1, t("mfa.codeRequired")) });
  const formRef = useRef<HTMLFormElement>(null);
  const form = useForm<Values>({ resolver: zodResolver(schema), shouldFocusError: false, defaultValues: { code: "" } });
  const [enrollment, setEnrollment] = useState<TOTPEnrollment | null>(null);
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [startError, setStartError] = useState<StartErrorKind>("");
  const [submitError, setSubmitError] = useState("");
  const [enrollmentExpired, setEnrollmentExpired] = useState(false);
  const [loading, setLoading] = useState(false);
  const [attempt, setAttempt] = useState(0);

  // Keep unstable callbacks / translation fn in refs and track completion so
  // parent re-renders or language switches never re-fetch a consumed ticket or
  // rotate the TOTP secret mid-scan.
  const onExpiredRef = useRef(onExpired);
  onExpiredRef.current = onExpired;
  const tRef = useRef(t);
  tRef.current = t;
  const completedRef = useRef(false);

  useEffect(() => {
    if (completedRef.current) return;
    let alive = true;
    setEnrollment(null);
    setStartError("");
    setSubmitError("");
    setEnrollmentExpired(false);
    const body = tenant === undefined ? { ticket: challenge.ticket } : { ticket: challenge.ticket, tenant };
    fetch("/api/v1/auth/login/mfa/totp/enrollment", {
      method: "POST",
      credentials: "include",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
      .then(async (res) => {
        if (!alive || completedRef.current) return;
        if (res.ok) {
          setEnrollment(await res.json() as TOTPEnrollment);
          return;
        }
        const code = await responseCode(res);
        if (code === "MFA_CHALLENGE_INVALID") {
          onExpiredRef.current(tRef.current("apiError.MFA_CHALLENGE_INVALID", { ns: "common" }));
        } else if (code === "MFA_ALREADY_ENROLLED") {
          onExpiredRef.current(tRef.current("apiError.MFA_ALREADY_ENROLLED", { ns: "common" }));
        } else if (code === "USER_DISABLED" || code === "ACCOUNT_LOCKED" || code === "TENANT_DISABLED") {
          onExpiredRef.current(tRef.current(`apiError.${code}`, { ns: "common" }));
        } else if (code === "MFA_UNAVAILABLE") {
          setStartError("MFA_UNAVAILABLE");
        } else {
          setStartError("startFailed");
        }
      })
      .catch(() => { if (alive && !completedRef.current) setStartError("startFailed"); });
    return () => { alive = false; };
  }, [attempt, challenge.ticket, tenant]);

  useEffect(() => {
    if (enrollment) form.setFocus("code");
  }, [enrollment, form]);

  async function copySecret(secret: string) {
    if (await copyText(secret)) message.success(t("mfa.copied"));
    else message.error(t("mfa.copyFailed"));
  }

  function restartSetup() {
    setSubmitError("");
    setEnrollmentExpired(false);
    form.reset({ code: "" });
    setAttempt((n) => n + 1);
  }

  async function submit(values: Values) {
    if (!enrollment || loading) return;
    setLoading(true);
    setSubmitError("");
    setEnrollmentExpired(false);
    try {
      const payload = { ticket: challenge.ticket, token: enrollment.token, code: values.code.trim() };
      const res = await fetch("/api/v1/auth/login/mfa/totp", {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(tenant === undefined ? payload : { ...payload, tenant }),
      });
      if (res.ok) {
        completedRef.current = true;
        let codes: string[] = [];
        try {
          const data = await res.json() as { recovery_codes?: unknown };
          if (Array.isArray(data.recovery_codes)) {
            codes = data.recovery_codes.filter((c): c is string => typeof c === "string");
          }
        } catch {
          codes = [];
        }
        if (codes.length > 0) setRecoveryCodes(codes);
        else onLogin();
        return;
      }
      if (res.status === 429) {
        setSubmitError(throttledText(t, res));
        return;
      }
      const code = await responseCode(res);
      if (code === "MFA_CHALLENGE_INVALID") {
        onExpiredRef.current(t("apiError.MFA_CHALLENGE_INVALID", { ns: "common" }));
      } else if (code === "MFA_ALREADY_ENROLLED") {
        onExpiredRef.current(t("apiError.MFA_ALREADY_ENROLLED", { ns: "common" }));
      } else if (code === "USER_DISABLED" || code === "ACCOUNT_LOCKED" || code === "TENANT_DISABLED") {
        onExpiredRef.current(t(`apiError.${code}`, { ns: "common" }));
      } else if (code === "MFA_ENROLLMENT_INVALID") {
        setSubmitError(t("apiError.MFA_ENROLLMENT_INVALID", { ns: "common" }));
        setEnrollmentExpired(true);
      } else if (code === "MFA_CODE_INVALID") {
        setSubmitError(t("apiError.MFA_CODE_INVALID", { ns: "common" }));
        form.reset({ code: "" });
        form.setFocus("code");
      } else if (code === "MFA_UNAVAILABLE") {
        setSubmitError(t("apiError.MFA_UNAVAILABLE", { ns: "common" }));
      } else {
        setSubmitError(t("failed"));
      }
    } catch {
      setSubmitError(t("failed"));
    } finally {
      setLoading(false);
    }
  }

  if (recoveryCodes) {
    return (
      <div className="flex flex-col gap-4">
        <p className="text-body text-fg-default">{t("mfa.enrollStep.done")}</p>
        <RecoveryCodesPanel codes={recoveryCodes} doneLabel={t("mfa.enrollStep.enterConsole")} onDone={onLogin} />
      </div>
    );
  }

  const startErrorText = startError === ""
    ? ""
    : startError === "startFailed"
      ? t("mfa.startFailed")
      : t(`apiError.${startError}`, { ns: "common" });

  return (
    <div className="flex flex-col gap-4">
      <Notice tone="info" title={t("mfa.enrollStep.title")}>
        {t("mfa.enrollStep.description", { username: challenge.username })}
      </Notice>
      {startErrorText && (
        <Notice tone="danger" role="alert" title={startErrorText} action={<Button variant="tertiary" size="sm" onClick={() => setAttempt((n) => n + 1)}>{tCommon("actions.retry")}</Button>} />
      )}
      {!startErrorText && !enrollment && <p role="status" className="text-body text-fg-muted">{t("mfa.starting")}</p>}
      {enrollment && (
        <form ref={formRef} noValidate onSubmit={formSubmit(form, () => formRef.current, submit)} className="flex flex-col gap-4">
          <p className="text-body text-fg-default">{t("mfa.scan")}</p>
          <OTPAuthQRCode value={enrollment.otpauth_uri} label={t("mfa.qrLabel")} />
          <div className="flex flex-col gap-1">
            <span className="text-label text-fg-muted">{t("mfa.manualKey")}</span>
            <div className="flex items-center gap-2">
              <code data-testid="mfa-secret" className="break-all rounded bg-surface-raised px-2 py-1 text-body">{enrollment.secret}</code>
              <Button type="button" variant="tertiary" size="sm" onClick={() => void copySecret(enrollment.secret)}>{t("mfa.copy")}</Button>
            </div>
          </div>
          <FormField control={form.control} name="code" required label={t("mfa.code")}>
            {(binding) => (
              <Input {...binding} size="lg" inputMode="numeric" autoComplete="one-time-code" spellCheck={false} disabled={loading}
                onChange={(event) => { binding.onChange(event); setSubmitError(""); setEnrollmentExpired(false); }} />
            )}
          </FormField>
          {submitError && (
            <Notice
              tone="danger"
              role="alert"
              title={submitError}
              action={enrollmentExpired ? <Button type="button" variant="tertiary" size="sm" onClick={restartSetup}>{t("mfa.restart")}</Button> : undefined}
            />
          )}
          <Button type="submit" variant="primary" size="lg" className="w-full" loading={loading}>{t("mfa.enrollStep.submit")}</Button>
        </form>
      )}
      <Button variant="link" size="md" className="w-full" disabled={loading} onClick={onBack}>{t("mfa.signIn.back")}</Button>
    </div>
  );
}
