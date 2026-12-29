import { useEffect, useRef, useState } from "react";
import { useForm, type FieldPath } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Checkbox } from "../../components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { FormField } from "../../ui-kit/form/FormField";
import { formSubmit } from "../../ui-kit/form/submit";
import { Notice } from "../../ui-kit/Notice";
import { PasswordInput } from "../../ui-kit/PasswordInput";
import { RadioGroup, RadioItem } from "../../components/ui/radio-group";
import { api, TENANT_DISABLE_REASONS, type CreatedTenant, type CreateTenantRequest, type Tenant, type TenantDisableReason } from "../../api";
import { APIError, apiErrorText } from "../../apiError";
import { useDefaultAddress } from "../../extensions/featureAccess";

type CreateValues = { slug: string; name: string; username: string; password: string; displayName: string };

// The field each of the server's refusals of a creation is about; any other
// refusal (the tenant capacity, a limited server) is shown above the form.
const createFieldOf: Record<string, FieldPath<CreateValues>> = {
  TENANT_SLUG_INVALID: "slug",
  TENANT_SLUG_TAKEN: "slug",
  TENANT_NAME_INVALID: "name",
  USERNAME_INVALID: "username",
  IDENTITY_USERNAME_TAKEN: "username",
  PASSWORD_LENGTH: "password",
  PASSWORD_CHARACTERS: "password",
  PASSWORD_GUESSABLE: "password",
  LOCAL_PASSWORD_DISABLED: "password",
  DISPLAY_NAME_INVALID: "displayName",
};

const EMPTY: CreateValues = { slug: "", name: "", username: "", password: "", displayName: "" };
const dialogStyle = { width: "min(480px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" };

/** deriveTenantSlug builds a clean default slug from a display name while leaving final validation to the server. */
export function deriveTenantSlug(name: string): string {
  return name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^[^a-z]+/, "")
    .slice(0, 32)
    .replace(/-+$/, "");
}

/**
 * CreateTenantDialog creates a tenant and, when opted in, its first
 * administrator. Slug auto-derives from Name until edited directly, with a
 * live sign-in URL preview. The server judges every value; its refusals land
 * on the field they name.
 */
export function CreateTenantDialog({ open, onClose, onCreated, onRefused }: {
  open: boolean;
  onClose: () => void;
  onCreated: (tenant: CreatedTenant) => void;
  onRefused: () => void;
}) {
  const { t } = useTranslation("tenants");
  const { t: tCommon } = useTranslation("common");
  const consoleOrigin = useDefaultAddress("console").replace(/\/+$/, "");
  const formRef = useRef<HTMLFormElement>(null);
  const form = useForm<CreateValues>({ shouldFocusError: false, defaultValues: EMPTY });
  const slugTouched = useRef(false);
  const [addAdmin, setAddAdmin] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const slugValue = form.watch("slug");

  useEffect(() => {
    if (open) {
      form.reset(EMPTY);
      slugTouched.current = false;
      setAddAdmin(false);
      setError("");
    }
  }, [open, form]);

  const close = () => { if (!saving) onClose(); };

  async function submit(values: CreateValues) {
    setSaving(true);
    setError("");
    const body: CreateTenantRequest = { slug: values.slug.trim(), name: values.name };
    if (addAdmin) {
      body.admin = { username: values.username };
      if (values.password) body.admin.password = values.password;
      if (values.displayName) body.admin.display_name = values.displayName;
    }
    try {
      onCreated(await api.createTenant(body));
    } catch (err) {
      const field = err instanceof APIError ? createFieldOf[err.code] : undefined;
      if (field) {
        if (field === "username" || field === "password" || field === "displayName") setAddAdmin(true);
        form.setError(field, { message: apiErrorText(tCommon, err) }, { shouldFocus: true });
      } else {
        setError(apiErrorText(tCommon, err));
        onRefused();
      }
    } finally {
      setSaving(false);
    }
  }

  const clearError = () => error && setError("");
  const signInPreview = slugValue.trim() ? `${consoleOrigin}/t/${slugValue.trim()}/login` : "";
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) close(); }} disablePointerDismissal>
      <DialogContent className="flex flex-col" closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={saving} style={dialogStyle}>
        <DialogHeader>
          <DialogTitle>{t("createDialog.title")}</DialogTitle>
          <DialogDescription>{t("description")}</DialogDescription>
        </DialogHeader>
        <form ref={formRef} noValidate onSubmit={formSubmit(form, () => formRef.current, submit)} className="flex min-h-0 flex-col">
          <div className="-mx-1 flex min-h-0 flex-col gap-4 overflow-y-auto px-1 pb-1">
            {error && <Notice tone="danger" title={error} />}
            <FormField control={form.control} name="name" label={t("createDialog.name")}>
              {(binding) => (
                <Input
                  {...binding}
                  autoFocus
                  autoComplete="off"
                  disabled={saving}
                  onChange={(event) => {
                    binding.onChange(event);
                    if (!slugTouched.current) {
                      form.setValue("slug", deriveTenantSlug(event.target.value), { shouldValidate: false });
                      form.clearErrors("slug");
                    }
                    clearError();
                  }}
                />
              )}
            </FormField>
            <FormField
              control={form.control}
              name="slug"
              label={t("createDialog.slug")}
              description={signInPreview ? t("createDialog.signInPreview", { url: signInPreview }) : t("createDialog.slugHint")}
            >
              {(binding) => (
                <Input
                  {...binding}
                  autoComplete="off"
                  spellCheck={false}
                  disabled={saving}
                  onChange={(event) => {
                    slugTouched.current = true;
                    binding.onChange(event.target.value.toLowerCase());
                    clearError();
                  }}
                />
              )}
            </FormField>
            <label className="flex items-center gap-2 text-body text-fg-default cursor-pointer select-none">
              <Checkbox
                checked={addAdmin}
                disabled={saving}
                onCheckedChange={(next) => {
                  const enabled = Boolean(next);
                  setAddAdmin(enabled);
                  if (!enabled) {
                    form.setValue("username", "");
                    form.setValue("password", "");
                    form.setValue("displayName", "");
                    form.clearErrors(["username", "password", "displayName"]);
                  }
                }}
              />
              <span>{t("createDialog.addAdmin")}</span>
            </label>
            {addAdmin && (
              <div className="flex flex-col gap-4 pl-6">
                <FormField control={form.control} name="username" label={t("createDialog.username")}>
                  {(binding) => <Input {...binding} autoComplete="off" disabled={saving} onChange={(event) => { binding.onChange(event); clearError(); }} />}
                </FormField>
                <FormField control={form.control} name="displayName" label={t("createDialog.displayName")}>
                  {(binding) => <Input {...binding} autoComplete="off" disabled={saving} onChange={(event) => { binding.onChange(event); clearError(); }} />}
                </FormField>
                <FormField control={form.control} name="password" label={t("createDialog.password")} description={t("createDialog.passwordHint")}>
                  {(binding) => <PasswordInput {...binding} autoComplete="new-password" disabled={saving} onChange={(event) => { binding.onChange(event); clearError(); }} />}
                </FormField>
              </div>
            )}
          </div>
          <DialogFooter>
            <Button variant="ghost" onClick={close} disabled={saving}>{tCommon("actions.cancel")}</Button>
            <Button type="submit" variant="primary" loading={saving}>{t("createDialog.submit")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/** RenameTenantDialog changes a tenant's name; the server judges it. */
export function RenameTenantDialog({ tenant, onClose, onRenamed }: {
  tenant: Tenant | null;
  onClose: () => void;
  onRenamed: (tenant: Tenant) => void;
}) {
  const { t } = useTranslation("tenants");
  const { t: tCommon } = useTranslation("common");
  const formRef = useRef<HTMLFormElement>(null);
  const form = useForm<{ name: string }>({ shouldFocusError: false, defaultValues: { name: "" } });
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (tenant) { form.reset({ name: tenant.name }); setError(""); }
  }, [tenant, form]);

  const close = () => { if (!saving) onClose(); };

  async function submit(values: { name: string }) {
    if (!tenant) return;
    setSaving(true);
    setError("");
    try {
      onRenamed(await api.renameTenant(tenant.id, values.name));
    } catch (err) {
      if (err instanceof APIError && err.code === "TENANT_NAME_INVALID") form.setError("name", { message: apiErrorText(tCommon, err) }, { shouldFocus: true });
      else setError(apiErrorText(tCommon, err));
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog open={!!tenant} onOpenChange={(next) => { if (!next) close(); }} disablePointerDismissal>
      <DialogContent closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={saving} style={dialogStyle}>
        <DialogHeader>
          <DialogTitle>{t("renameDialog.title")}</DialogTitle>
          <DialogDescription>{tenant?.slug}</DialogDescription>
        </DialogHeader>
        <form ref={formRef} noValidate onSubmit={formSubmit(form, () => formRef.current, submit)} className="flex flex-col gap-4">
          {error && <Notice tone="danger" title={error} />}
          <FormField control={form.control} name="name" label={t("renameDialog.name")}>
            {(binding) => <Input {...binding} autoComplete="off" disabled={saving} onChange={(event) => { binding.onChange(event); if (error) setError(""); }} />}
          </FormField>
          <DialogFooter>
            <Button variant="ghost" onClick={close} disabled={saving}>{tCommon("actions.cancel")}</Button>
            <Button type="submit" variant="primary" loading={saving}>{t("renameDialog.submit")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/**
 * DisableTenantDialog disables a tenant for the reason chosen, after saying
 * what that does. The server judges the request; its refusal is shown above
 * the choice.
 */
export function DisableTenantDialog({ tenant, onClose, onDisabled }: {
  tenant: Tenant | null;
  onClose: () => void;
  onDisabled: (tenant: Tenant) => void;
}) {
  const { t } = useTranslation("tenants");
  const { t: tCommon } = useTranslation("common");
  const [reason, setReason] = useState<TenantDisableReason>("admin");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (tenant) { setReason("admin"); setError(""); }
  }, [tenant]);

  const close = () => { if (!saving) onClose(); };

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    if (!tenant) return;
    setSaving(true);
    setError("");
    try {
      onDisabled(await api.disableTenant(tenant.id, reason));
    } catch (err) {
      setError(apiErrorText(tCommon, err));
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog open={!!tenant} onOpenChange={(next) => { if (!next) close(); }} disablePointerDismissal>
      <DialogContent closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={saving} style={dialogStyle}>
        <DialogHeader>
          <DialogTitle>{t("disableDialog.title", { name: tenant?.name ?? "" })}</DialogTitle>
          <DialogDescription>{t("disableDialog.effect")}</DialogDescription>
        </DialogHeader>
        <form noValidate onSubmit={(event) => void submit(event)} className="flex flex-col gap-4">
          {error && <Notice tone="danger" title={error} />}
          <Notice tone="warning" title={t("disableDialog.replicas")} />
          <div className="flex flex-col gap-2">
            <span id="tenant-disable-reason" className="text-label text-fg-default">{t("disableDialog.reason")}</span>
            <RadioGroup aria-labelledby="tenant-disable-reason" value={reason} disabled={saving} onValueChange={(value) => setReason(value as TenantDisableReason)}>
              {TENANT_DISABLE_REASONS.map((value, index) => <RadioItem key={value} index={index} value={value} label={t(`reason.${value}`)} />)}
            </RadioGroup>
          </div>
          <DialogFooter>
            <Button variant="ghost" onClick={close} disabled={saving}>{tCommon("actions.cancel")}</Button>
            <Button type="submit" variant="destructive" loading={saving}>{t("disableDialog.submit")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
