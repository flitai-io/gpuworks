import { TableAction } from "@/components/resourceTable/TableAction";
import { useReducer, useRef, useState } from "react";
import { zodResolver } from "@hookform/resolvers/zod";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";
import { api, usePolling, type List, type PlatformToken } from "../../api";
import { apiErrorText } from "../../apiError";
import ResourceTable, { type ResourceColumn } from "../../components/resourceTable/ResourceTable";
import { Badge, type BadgeColor } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { RadioGroup, RadioGroupItem } from "../../components/ui/radio-group";
import { formatTime } from "../../i18n/datetime";
import { useDefaultAddress } from "../../extensions/featureAccess";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { message } from "../../ui-kit/feedback";
import { FormField } from "../../ui-kit/form/FormField";
import { formSubmit } from "../../ui-kit/form/submit";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import { OptionSelect } from "../../ui-kit/OptionSelect";

/** The tag colour of each scope, least to most powerful. The create dialog
 * lists the scopes as a literal options array: the browser coverage inventory
 * reads the option values from it. */
const SCOPE_COLOR: Record<PlatformToken["scope"], BadgeColor> = { read: "blue", recoverable: "amber", write: "orange" };

/** Lifetimes offered when a token is created; 0 is "never expires". */
const EXPIRY_DAYS = [0, 30, 90, 365];

/**
 * PlatformTokensCard manages the signed-in user's platform API tokens: the
 * credential for the management API and MCP, as opposed to the gateway keys
 * that call deployed models. The page shows a created token, once.
 */
export default function PlatformTokensCard({ onCreated }: { onCreated: (token: string) => void }) {
  const { t } = useTranslation("apikeys");
  const { t: tCommon } = useTranslation("common");
  const consoleOrigin = useDefaultAddress("console");
  // Refresh through the polling effect so a late response cannot fetch after unmount.
  const [listVersion, refreshList] = useReducer((version: number) => version + 1, 0);
  const { data, refetch, loading, error, updatedAt } = usePolling<List<PlatformToken>>(api.platformTokens, 15000, [listVersion]);
  const [createOpen, setCreateOpen] = useState(false);

  const columns: ResourceColumn<PlatformToken>[] = [
    { key: "name", role: "name", title: t("table.name"), width: 200, sortValue: (k) => k.name, render: (_: unknown, k: PlatformToken) => k.name },
    { key: "prefix", title: t("table.prefix"), width: 150, render: (_: unknown, k: PlatformToken) => <code className="font-mono text-body">{k.prefix}</code> },
    {
      key: "scope", title: t("platform.scope"), width: 110, sortValue: (k) => k.scope,
      render: (_: unknown, k: PlatformToken) => <Badge size="sm" color={SCOPE_COLOR[k.scope] ?? "blue"}>{t(`platform.scopes.${k.scope}`)}</Badge>,
    },
    { key: "last_used_at", title: t("table.lastUsed"), width: 170, sortValue: (k) => k.last_used_at ?? "", render: (_: unknown, k: PlatformToken) => formatTime(k.last_used_at ?? undefined, t("never")) },
    { key: "expires_at", title: t("platform.expiresAt"), width: 170, sortValue: (k) => k.expires_at ?? "", render: (_: unknown, k: PlatformToken) => (k.expires_at ? formatTime(k.expires_at) : t("platform.noExpiry")) },
    { key: "created_at", title: t("table.createdAt"), width: 170, sortValue: (k) => k.created_at, render: (_: unknown, k: PlatformToken) => formatTime(k.created_at) },
    {
      key: "action",
      role: "actions",
      width: 80,
      render: (_: unknown, k: PlatformToken) => (
        <ConfirmPopover
          destructive
          title={t("platform.revokeConfirm", { name: k.name })}
          confirmText={t("platform.revoke")}
          cancelText={t("actions.cancel")}
          onConfirm={async () => {
            try {
              await api.deletePlatformToken(k.id);
              message.success(t("platform.revoked"));
              refreshList();
            } catch (e) {
              message.error(apiErrorText(tCommon, e));
            }
          }}
          trigger={<TableAction icon="block" danger label={t("platform.revoke")} />}
        />
      ),
    },
  ];

  return (
    <>
      <p className="mb-4 text-body text-fg-muted">{t("platform.description")} <HelpTip content={t("platform.help")} /></p>
      <ResourceTable<PlatformToken>
        tableId="platform-tokens"
        toolbarExtra={<Button variant="primary" leadingIcon={ConsoleIcon.add} onClick={() => setCreateOpen(true)}>{t("platform.create")}</Button>}
        rowKey="id"
        columns={columns}
        data={data?.items ?? []}
        loading={loading}
        error={error}
        search={{ label: t("search"), emptyDescription: t("noMatch"), text: (token) => [token.name, token.prefix] }}
        onRefresh={refetch}
        updatedAt={updatedAt}
        emptyKind="data"
        emptyDescription={t("platform.empty")}
      />
      <Notice className="mt-4" title={t("usage")}>
        <pre className="code-block mt-1">
          {`curl ${consoleOrigin}/api/v1/nodes \\
  -H "Authorization: Bearer <gwp_token>"`}
        </pre>
      </Notice>
      <CreateModal
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        onCreated={(token) => {
          setCreateOpen(false);
          onCreated(token);
          refreshList();
        }}
      />
    </>
  );
}

type TokenDraft = { name: string; scope: PlatformToken["scope"]; expires_in_days: number };
const NEW_TOKEN: TokenDraft = { name: "", scope: "read", expires_in_days: 0 };

function CreateModal({ open, onClose, onCreated }: { open: boolean; onClose: () => void; onCreated: (token: string) => void }) {
  const { t } = useTranslation("apikeys");
  const { t: tCommon } = useTranslation("common");
  const root = useRef<HTMLFormElement>(null);
  const form = useForm<TokenDraft>({
    resolver: zodResolver(z.object({
      name: z.string()
        .refine((name) => name.trim() !== "", t("create.nameRequired"))
        .refine((name) => new TextEncoder().encode(name.trim()).length <= 128, t("platform.nameTooLong")),
      scope: z.enum(["read", "recoverable", "write"]),
      expires_in_days: z.number(),
    })),
    mode: "onChange", shouldFocusError: false, defaultValues: NEW_TOKEN,
  });
  const [submitting, setSubmitting] = useState(false);
  const submittingRef = useRef(false);

  const submit = async (v: TokenDraft) => {
    if (submittingRef.current) return;
    submittingRef.current = true;
    setSubmitting(true);
    try {
      const res = await api.createPlatformToken({ name: v.name.trim(), scope: v.scope, expires_in_days: v.expires_in_days || undefined });
      form.reset(NEW_TOKEN);
      onCreated(res.token);
    } catch (e) {
      message.error(apiErrorText(tCommon, e));
    } finally {
      submittingRef.current = false;
      setSubmitting(false);
    }
  };
  // Closed without creating, the draft waits for the next opening; what was wrong with it does not.
  const close = () => {
    if (submitting) return;
    form.clearErrors();
    onClose();
  };

  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) close(); }}>
      <DialogContent size="lg" className="flex flex-col" closeButtonLabel={t("actions.close")} closeButtonDisabled={submitting}>
        <DialogHeader><DialogTitle>{t("platform.createTitle")}</DialogTitle></DialogHeader>
        <form ref={root} noValidate className="flex min-h-0 flex-col" onSubmit={formSubmit(form, () => root.current, submit)}>
          <div className="-mx-1 flex min-h-0 flex-col gap-4 overflow-y-auto px-1 pb-1">
            <FormField control={form.control} name="name" label={t("table.name")} required>
              {(field) => <Input {...field} placeholder={t("platform.namePlaceholder")} />}
            </FormField>
            <FormField control={form.control} name="scope" label={t("platform.scope")} description={t("platform.scopeHelp")}>
              {(field) => <RadioGroup aria-label={t("platform.scope")} aria-describedby={field["aria-describedby"]} value={field.value} onValueChange={field.onChange} className="flex flex-wrap gap-x-6 gap-y-2">
                {[
                  { value: "read", label: t("platform.scopes.read") },
                  { value: "recoverable", label: t("platform.scopes.recoverable") },
                  { value: "write", label: t("platform.scopes.write") },
                ].map((option) => (
                  <label key={option.value} className="inline-flex cursor-pointer items-center gap-2 text-body text-fg-default">
                    <RadioGroupItem value={option.value} aria-label={option.label} />
                    {option.label}
                  </label>
                ))}
              </RadioGroup>}
            </FormField>
            <FormField control={form.control} name="expires_in_days" label={t("platform.expiresAt")}>
              {(field) => <OptionSelect id={field.id} aria-label={t("platform.expiresAt")} value={String(field.value)} onChange={(days) => field.onChange(Number(days))}
                options={EXPIRY_DAYS.map((days) => ({ value: String(days), label: days === 0 ? t("platform.noExpiry") : t("platform.days", { count: days }) }))} />}
            </FormField>
          </div>
          <DialogFooter>
            <Button variant="ghost" disabled={submitting} onClick={close}>{t("actions.cancel")}</Button>
            <Button type="submit" variant="primary" loading={submitting}>{t("actions.create")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
