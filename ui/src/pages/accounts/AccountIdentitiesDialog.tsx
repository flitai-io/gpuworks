import { useCallback, useEffect, useRef, useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { message } from "../../ui-kit/feedback";
import { FormField } from "../../ui-kit/form/FormField";
import { formSubmit } from "../../ui-kit/form/submit";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { api, type ExternalIdentity, type ManagedUser } from "../../api";
import { apiErrorText } from "../../apiError";
import { formatTime } from "../../i18n/datetime";

type LinkValues = { source: string; subject: string };
const EMPTY: LinkValues = { source: "", subject: "" };
const dialogStyle = { width: "min(560px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" };

/**
 * AccountIdentitiesDialog lists external identity links of an account and lets
 * administrators with users.manage link or unlink them (ADR 0085).
 */
export function AccountIdentitiesDialog({ user, tenantId, canManage, onClose }: {
  user: ManagedUser | null;
  tenantId?: number;
  canManage: boolean;
  onClose: () => void;
}) {
  const { t } = useTranslation("accounts");
  const { t: tCommon } = useTranslation("common");
  const formRef = useRef<HTMLFormElement>(null);
  const form = useForm<LinkValues>({ shouldFocusError: false, defaultValues: EMPTY });
  const [items, setItems] = useState<ExternalIdentity[]>([]);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);
  const [linkError, setLinkError] = useState("");
  const [reads, setReads] = useState(0);
  const refresh = useCallback(() => setReads((n) => n + 1), []);

  useEffect(() => {
    if (!user) return;
    form.reset(EMPTY);
    setLinkError("");
  }, [user, form]);

  useEffect(() => {
    if (!user) return;
    const controller = new AbortController();
    setLoading(true);
    setLoadError("");
    api.userIdentities(user.id, tenantId, controller.signal)
      .then((res) => { setItems(res.items); })
      .catch((err: unknown) => { if (!controller.signal.aborted) setLoadError(apiErrorText(tCommon, err)); })
      .finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [user, tenantId, reads, tCommon]);

  const close = () => { if (!saving) onClose(); };

  async function submit(values: LinkValues) {
    if (!user) return;
    setSaving(true);
    setLinkError("");
    try {
      await api.linkUserIdentity(user.id, values.source.trim(), values.subject.trim(), tenantId);
      form.reset(EMPTY);
      message.success(t("identitiesDialog.linked"));
      refresh();
    } catch (err) {
      setLinkError(apiErrorText(tCommon, err));
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog open={!!user} onOpenChange={(next) => { if (!next) close(); }} disablePointerDismissal>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={saving} style={dialogStyle}>
        <DialogHeader>
          <DialogTitle>{t("identitiesDialog.title", { username: user?.username ?? "" })}</DialogTitle>
          <DialogDescription>{t("identitiesDialog.description")}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          {loading ? <Spinner label={t("identitiesDialog.title", { username: user?.username ?? "" })} /> : loadError ? (
            <Notice tone="danger" title={t("identitiesDialog.loadFailed")} action={<Button variant="secondary" size="sm" onClick={refresh}>{tCommon("actions.retry")}</Button>}>{loadError}</Notice>
          ) : items.length === 0 ? (
            <p className="m-0 text-body text-fg-muted">{t("identitiesDialog.empty")}</p>
          ) : (
            <div className="flex flex-col gap-2">
              {items.map((item) => (
                <div key={item.id} className="flex items-center justify-between gap-3 rounded-md border border-border-default px-3 py-2">
                  <div className="min-w-0 flex flex-col">
                    <div className="flex items-center gap-2 text-body">
                      <code>{item.source}</code>
                      <code className="truncate text-fg-muted">{item.subject}</code>
                    </div>
                    <span className="text-label text-fg-muted">
                      {t("identitiesDialog.lastSignIn")}: {item.last_sign_in_at ? formatTime(item.last_sign_in_at) : t("identitiesDialog.neverSignedIn")}
                    </span>
                  </div>
                  {canManage && user && (
                    <ConfirmPopover
                      trigger={<Button variant="ghost" size="sm">{t("identitiesDialog.unlink")}</Button>}
                      title={t("identitiesDialog.unlinkConfirm", { source: item.source, username: user.username })}
                      confirmText={t("identitiesDialog.unlink")}
                      onConfirm={async () => {
                        try { await api.unlinkUserIdentity(user.id, item.id, tenantId); } catch (err) { throw new Error(apiErrorText(tCommon, err)); }
                        message.success(t("identitiesDialog.unlinked"));
                        refresh();
                      }}
                    />
                  )}
                </div>
              ))}
            </div>
          )}

          {canManage && (
            <form ref={formRef} noValidate onSubmit={formSubmit(form, () => formRef.current, submit)} className="flex flex-col gap-3 border-t border-border-default pt-4">
              {linkError && <Notice tone="danger" title={linkError} />}
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <FormField control={form.control} name="source" label={t("identitiesDialog.source")}>
                  {(binding) => <Input {...binding} autoComplete="off" spellCheck={false} disabled={saving} onChange={(e) => { binding.onChange(e); if (linkError) setLinkError(""); }} />}
                </FormField>
                <FormField control={form.control} name="subject" label={t("identitiesDialog.subject")}>
                  {(binding) => <Input {...binding} autoComplete="off" spellCheck={false} disabled={saving} onChange={(e) => { binding.onChange(e); if (linkError) setLinkError(""); }} />}
                </FormField>
              </div>
              <div className="flex justify-end">
                <Button type="submit" variant="secondary" size="sm" loading={saving}>{t("identitiesDialog.link")}</Button>
              </div>
            </form>
          )}
        </div>
        <DialogFooter>
          <Button variant="ghost" onClick={close} disabled={saving}>{tCommon("actions.close")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
