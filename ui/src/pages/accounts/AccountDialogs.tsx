import { useEffect, useRef, useState } from "react";
import { useForm, type FieldPath } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { RadioGroup, RadioItem } from "../../components/ui/radio-group";
import { FormField } from "../../ui-kit/form/FormField";
import { formSubmit } from "../../ui-kit/form/submit";
import { Notice } from "../../ui-kit/Notice";
import { PasswordInput } from "../../ui-kit/PasswordInput";
import { ACCOUNT_LOCK_REASONS, api, type AccountLockReason, type CreateUserRequest, type ManagedUser } from "../../api";
import { APIError, apiErrorText } from "../../apiError";

type CreateValues = { username: string; password: string; displayName: string };

const createFieldOf: Record<string, FieldPath<CreateValues>> = {
  USERNAME_INVALID: "username",
  IDENTITY_USERNAME_TAKEN: "username",
  PASSWORD_LENGTH: "password",
  PASSWORD_CHARACTERS: "password",
  PASSWORD_GUESSABLE: "password",
  LOCAL_PASSWORD_DISABLED: "password",
  DISPLAY_NAME_INVALID: "displayName",
};

const passwordFieldCodes = new Set([
  "PASSWORD_LENGTH",
  "PASSWORD_CHARACTERS",
  "PASSWORD_GUESSABLE",
  "LOCAL_PASSWORD_DISABLED",
]);

const EMPTY_CREATE: CreateValues = { username: "", password: "", displayName: "" };
const dialogStyle = { width: "min(480px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" };

/**
 * CreateAccountDialog creates a member account in the active tenant; every
 * value is judged by the server, and field-level refusals focus their input.
 */
export function CreateAccountDialog({ open, tenantId, onClose, onCreated }: {
  open: boolean;
  tenantId?: number;
  onClose: () => void;
  onCreated: (user: ManagedUser) => void;
}) {
  const { t } = useTranslation("accounts");
  const { t: tCommon } = useTranslation("common");
  const formRef = useRef<HTMLFormElement>(null);
  const form = useForm<CreateValues>({ shouldFocusError: false, defaultValues: EMPTY_CREATE });
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (open) { form.reset(EMPTY_CREATE); setError(""); }
  }, [open, form]);

  const close = () => { if (!saving) onClose(); };

  async function submit(values: CreateValues) {
    setSaving(true);
    setError("");
    const body: CreateUserRequest = { username: values.username };
    if (values.password) body.password = values.password;
    if (values.displayName) body.display_name = values.displayName;
    try {
      onCreated(await api.createUser(body, tenantId));
    } catch (err) {
      const field = err instanceof APIError ? createFieldOf[err.code] : undefined;
      if (field) form.setError(field, { message: apiErrorText(tCommon, err) }, { shouldFocus: true });
      else setError(apiErrorText(tCommon, err));
    } finally {
      setSaving(false);
    }
  }

  const clearError = () => error && setError("");
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) close(); }} disablePointerDismissal>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={saving} style={dialogStyle}>
        <DialogHeader>
          <DialogTitle>{t("createDialog.title")}</DialogTitle>
          <DialogDescription>{t("createDialog.description")}</DialogDescription>
        </DialogHeader>
        <form ref={formRef} noValidate onSubmit={formSubmit(form, () => formRef.current, submit)} className="flex flex-col gap-4">
          {error && <Notice tone="danger" title={error} />}
          <FormField control={form.control} name="username" label={t("createDialog.username")}>
            {(binding) => <Input {...binding} autoComplete="off" spellCheck={false} disabled={saving} onChange={(e) => { binding.onChange(e); clearError(); }} />}
          </FormField>
          <FormField control={form.control} name="password" label={t("createDialog.password")} description={t("createDialog.passwordHint")}>
            {(binding) => <PasswordInput {...binding} autoComplete="new-password" disabled={saving} onChange={(e) => { binding.onChange(e); clearError(); }} />}
          </FormField>
          <FormField control={form.control} name="displayName" label={t("createDialog.displayName")}>
            {(binding) => <Input {...binding} autoComplete="off" disabled={saving} onChange={(e) => { binding.onChange(e); clearError(); }} />}
          </FormField>
          <DialogFooter>
            <Button variant="ghost" onClick={close} disabled={saving}>{tCommon("actions.cancel")}</Button>
            <Button type="submit" variant="primary" loading={saving}>{t("createDialog.submit")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/** DisplayNameDialog sets or clears an account's display name (ADR 0135). */
export function DisplayNameDialog({ user, tenantId, onClose, onSaved }: {
  user: ManagedUser | null;
  tenantId?: number;
  onClose: () => void;
  onSaved: (user: ManagedUser) => void;
}) {
  const { t } = useTranslation("accounts");
  const { t: tCommon } = useTranslation("common");
  const formRef = useRef<HTMLFormElement>(null);
  const form = useForm<{ displayName: string }>({ shouldFocusError: false, defaultValues: { displayName: "" } });
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (user) { form.reset({ displayName: user.display_name }); setError(""); }
  }, [user, form]);

  const close = () => { if (!saving) onClose(); };

  async function submit(values: { displayName: string }) {
    if (!user) return;
    setSaving(true);
    setError("");
    try {
      onSaved(await api.setUserDisplayName(user.id, values.displayName, tenantId));
    } catch (err) {
      if (err instanceof APIError && err.code === "DISPLAY_NAME_INVALID") {
        form.setError("displayName", { message: apiErrorText(tCommon, err) }, { shouldFocus: true });
      } else {
        setError(apiErrorText(tCommon, err));
      }
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog open={!!user} onOpenChange={(next) => { if (!next) close(); }} disablePointerDismissal>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={saving} style={dialogStyle}>
        <DialogHeader>
          <DialogTitle>{t("displayNameDialog.title")}</DialogTitle>
          <DialogDescription>{user?.username}</DialogDescription>
        </DialogHeader>
        <form ref={formRef} noValidate onSubmit={formSubmit(form, () => formRef.current, submit)} className="flex flex-col gap-4">
          {error && <Notice tone="danger" title={error} />}
          <FormField control={form.control} name="displayName" label={t("displayNameDialog.label")} description={t("displayNameDialog.hint")}>
            {(binding) => <Input {...binding} autoComplete="off" disabled={saving} onChange={(e) => { binding.onChange(e); if (error) setError(""); }} />}
          </FormField>
          <DialogFooter>
            <Button variant="ghost" onClick={close} disabled={saving}>{tCommon("actions.cancel")}</Button>
            <Button type="submit" variant="primary" loading={saving}>{t("displayNameDialog.submit")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/** ResetPasswordDialog resets another account's local password (ADR 0136 decision 1.3). */
export function ResetPasswordDialog({ user, tenantId, onClose, onReset }: {
  user: ManagedUser | null;
  tenantId?: number;
  onClose: () => void;
  onReset: (user: ManagedUser) => void;
}) {
  const { t } = useTranslation("accounts");
  const { t: tCommon } = useTranslation("common");
  const formRef = useRef<HTMLFormElement>(null);
  const form = useForm<{ password: string }>({ shouldFocusError: false, defaultValues: { password: "" } });
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (user) { form.reset({ password: "" }); setError(""); }
  }, [user, form]);

  const close = () => { if (!saving) onClose(); };

  async function submit(values: { password: string }) {
    if (!user) return;
    setSaving(true);
    setError("");
    try {
      onReset(await api.resetUserPassword(user.id, values.password, tenantId));
    } catch (err) {
      if (err instanceof APIError && passwordFieldCodes.has(err.code)) {
        form.setError("password", { message: apiErrorText(tCommon, err) }, { shouldFocus: true });
      } else {
        setError(apiErrorText(tCommon, err));
      }
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog open={!!user} onOpenChange={(next) => { if (!next) close(); }} disablePointerDismissal>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={saving} style={dialogStyle}>
        <DialogHeader>
          <DialogTitle>{t("passwordDialog.title", { username: user?.username ?? "" })}</DialogTitle>
          <DialogDescription>{t("passwordDialog.description")}</DialogDescription>
        </DialogHeader>
        <form ref={formRef} noValidate onSubmit={formSubmit(form, () => formRef.current, submit)} className="flex flex-col gap-4">
          {error && <Notice tone="danger" title={error} />}
          <FormField control={form.control} name="password" label={t("passwordDialog.password")}>
            {(binding) => <PasswordInput {...binding} autoComplete="new-password" disabled={saving} onChange={(e) => { binding.onChange(e); if (error) setError(""); }} />}
          </FormField>
          <DialogFooter>
            <Button variant="ghost" onClick={close} disabled={saving}>{tCommon("actions.cancel")}</Button>
            <Button type="submit" variant="primary" loading={saving}>{t("passwordDialog.submit")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/** LockAccountDialog locks an account for a chosen reason and optional expiry (ADR 0100 decision 2). */
export function LockAccountDialog({ user, tenantId, onClose, onLocked }: {
  user: ManagedUser | null;
  tenantId?: number;
  onClose: () => void;
  onLocked: (user: ManagedUser) => void;
}) {
  const { t } = useTranslation("accounts");
  const { t: tCommon } = useTranslation("common");
  const [reason, setReason] = useState<AccountLockReason>("admin");
  const [until, setUntil] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (user) { setReason("admin"); setUntil(""); setError(""); }
  }, [user]);

  const close = () => { if (!saving) onClose(); };

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    if (!user) return;
    setSaving(true);
    setError("");
    const untilISO = until ? new Date(until).toISOString() : undefined;
    try {
      onLocked(await api.lockUser(user.id, reason, untilISO, tenantId));
    } catch (err) {
      setError(apiErrorText(tCommon, err));
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog open={!!user} onOpenChange={(next) => { if (!next) close(); }} disablePointerDismissal>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={saving} style={dialogStyle}>
        <DialogHeader>
          <DialogTitle>{t("lockDialog.title", { username: user?.username ?? "" })}</DialogTitle>
          <DialogDescription>{t("lockDialog.description")}</DialogDescription>
        </DialogHeader>
        <form noValidate onSubmit={(e) => void submit(e)} className="flex flex-col gap-4">
          {error && <Notice tone="danger" title={error} />}
          <div className="flex flex-col gap-2">
            <span id="account-lock-reason" className="text-label text-fg-default">{t("lockDialog.reason")}</span>
            <RadioGroup aria-labelledby="account-lock-reason" value={reason} disabled={saving} onValueChange={(v) => setReason(v as AccountLockReason)}>
              {ACCOUNT_LOCK_REASONS.map((value, index) => <RadioItem key={value} index={index} value={value} label={t(`reason.${value}`)} />)}
            </RadioGroup>
          </div>
          <div className="flex flex-col gap-1">
            <label htmlFor="account-lock-until" className="text-label text-fg-default">{t("lockDialog.until")}</label>
            <Input id="account-lock-until" type="datetime-local" value={until} disabled={saving} onChange={(e) => { setUntil(e.target.value); if (error) setError(""); }} />
            <span className="text-label text-fg-muted">{t("lockDialog.untilHint")}</span>
          </div>
          <DialogFooter>
            <Button variant="ghost" onClick={close} disabled={saving}>{tCommon("actions.cancel")}</Button>
            <Button type="submit" variant="destructive" loading={saving}>{t("lockDialog.submit")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
