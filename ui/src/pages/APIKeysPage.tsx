import { TableAction, TableMenuItem } from "@/components/resourceTable/TableAction";
import { useEffect, useRef, useState } from "react";
import { useDefaultAddress } from "../extensions/featureAccess";
import { zodResolver } from "@hookform/resolvers/zod";
import { useForm } from "react-hook-form";
import { z } from "zod";
import { TabItem, TabPanel, Tabs, TabsList } from "../ui-kit/Tabs";
import { Link, useSearchParams } from "react-router-dom";
import { api, usePolling, type ApiKey, type ApiKeyScope, type List } from "../api";
import { analyticsApi, type KeyUsageList, type UsageCounts } from "../analyticsApi";
import ResourceTable, { type ResourceColumn } from "../components/resourceTable/ResourceTable";
import PageHeader from "../components/PageHeader";
import { formatTime } from "../i18n/datetime";
import { useTranslation } from "react-i18next";
import { fmtCompact, fmtInt } from "./analytics/format";
import PlatformTokensCard from "./apikeys/PlatformTokensCard";
import { ALL_DEPLOYMENTS, KeyScopeCell, KeyScopeInput, KeyScopeModal, scopeRequest, scopeSchema } from "./apikeys/KeyScope";
import SecretModal from "./apikeys/SecretModal";
import { KeyPriorityCell, usePriorityClasses } from "./apikeys/KeyPriority";
import { Badge } from "../components/ui/badge";
import { Button } from "../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../components/ui/dialog";
import { DropdownContent, DropdownMenu, DropdownSeparator, DropdownTrigger } from "../components/ui/dropdown";
import { Input } from "../components/ui/input";
import { Switch } from "../ui-kit/Switch";
import { Tooltip } from "../components/ui/tooltip";
import { ConfirmPopover } from "../ui-kit/ConfirmPopover";
import { confirm, message } from "../ui-kit/feedback";
import { FormField } from "../ui-kit/form/FormField";
import { formSubmit } from "../ui-kit/form/submit";
import { HelpTip } from "../ui-kit/HelpTip";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { Notice } from "../ui-kit/Notice";
import { manifestGrants, useConsoleActions } from "../extensions/featureAccess";

/**
 * Inference keys can still be read if the manifest is unavailable. Writes
 * require an explicit grant, as does listing platform tokens.
 */
export default function APIKeysPage() {
  const { t } = useTranslation("apikeys");
  const { actions, manifest } = useConsoleActions();
  const [params, setParams] = useSearchParams();
  // Keep a one-time result visible even if a tab loses access while the request runs.
  // Two requests can finish on different tabs. Do not replace a secret
  // the user has not yet saved with the next response.
  const nextResult = useRef(0);
  const [secrets, setSecrets] = useState<{ id: number; value: string }[]>([]);
  const showSecret = (value: string) => {
    const result = { id: ++nextResult.current, value };
    setSecrets((current) => [...current, result]);
  };
  const keysShown = manifestGrants(manifest, "apikeys.read");
  const platformShown = actions.has("platform_tokens.manage");
  const tab = platformShown && params.get("tab") === "platform" ? "platform" : "inference";
  return (
    <>
      <PageHeader
        title={t("title")}
      />
      {keysShown ? (
        <Tabs variant="underline" value={tab} onValueChange={value => {
          const next = new URLSearchParams(params);
          next.set("tab", value);
          setParams(next);
        }}>
          <TabsList activationMode="manual" aria-label={t("title")} className="mb-4">
            <TabItem value="inference" label={t("gateway.title")} />
            {platformShown && <TabItem value="platform" label={t("platform.title")} />}
          </TabsList>
          {/* Browser history can change the tab while a draft or one-time secret is open. */}
          <TabPanel value="inference" keepMounted><InferenceKeys onSecret={showSecret} /></TabPanel>
          {platformShown && <TabPanel value="platform" keepMounted><PlatformTokensCard onCreated={showSecret} /></TabPanel>}
        </Tabs>
      ) : platformShown && (
        <>
          <h2 className="mb-2 text-body font-semibold">{t("platform.title")}</h2>
          <PlatformTokensCard onCreated={showSecret} />
        </>
      )}
      <SecretModal key={secrets[0]?.id} secret={secrets[0]?.value ?? null} onClose={() => setSecrets((current) => current.slice(1))} />
    </>
  );
}

function InferenceKeys({ onSecret }: { onSecret: (value: string) => void }) {
  const { t, i18n } = useTranslation("apikeys");
  const language = i18n.resolvedLanguage ?? "en";
  const { data, refetch, loading, error, updatedAt } = usePolling<List<ApiKey>>(api.apiKeys, 15000);
  const [createOpen, setCreateOpen] = useState(false);
  const [renaming, setRenaming] = useState<ApiKey | null>(null);
  const [showRevoked, setShowRevoked] = useState(false);
  const [editing, setEditing] = useState<ApiKey | null>(null);
  // Token usage is a convenience beside the keys: while it loads, or if it
  // fails, its columns read as a dash and the table is unaffected.
  const usage = usePolling<KeyUsageList>(() => analyticsApi.keyUsage(), 60000);
  // What else the viewer may do here is the manifest's: an account outside
  // the default tenant holds keys without reading the platform's priority
  // classes or Usage analytics.
  const { actions, manifest } = useConsoleActions();
  const mayManage = actions.has("apikeys.manage");
  const priorityClasses = usePriorityClasses(manifestGrants(manifest, "priority_classes.read"));
  const opensUsage = manifestGrants(manifest, "usage.read");
  // Key and usage polls can straddle a rotation. Only fall back to the
  // prefix for a response from a server that omits the stable ID.
  const summaries = usage.data?.items ?? [];
  const byID = new Map(summaries.filter((u) => u.api_key_id).map((u) => [u.api_key_id, u]));
  const byPrefix = new Map(summaries.map((u) => [u.prefix, u]));
  const countsFor = (k: ApiKey) => {
    const current = byPrefix.get(k.prefix);
    return k.id ? (byID.get(k.id) ?? (current?.api_key_id ? undefined : current)) : current;
  };
  const keys = data?.items ?? [];
  const revokedCount = keys.filter((k) => k.revoked_at).length;
  const shown = showRevoked ? keys : keys.filter((k) => !k.revoked_at);

  // tokensCell is a key's prompt + completion tokens over a period, linking to
  // that period's usage in Usage analytics for a viewer who may open it; no
  // record at all is a dash.
  const tokensCell = (k: ApiKey, counts: UsageCounts | undefined, range: "today" | "7d") => {
    if (!counts) return "—";
    const total = counts.prompt_tokens + counts.completion_tokens;
    const text = fmtCompact(total, language);
    if (counts.requests === 0) return text;
    return (
      <Tooltip content={t("tokens.tooltip", { input: fmtInt(counts.prompt_tokens), cached: fmtInt(counts.cached_tokens), output: fmtInt(counts.completion_tokens) })}>
        {opensUsage
          ? <Link to={`/analytics/usage?${k.id ? "key=" + k.id : "keyPrefix=" + encodeURIComponent(k.prefix)}&range=${range}`} aria-label={t("tokens.open", { tokens: text, name: k.name })}>{text}</Link>
          : <span>{text}</span>}
      </Tooltip>
    );
  };
  const tokensOf = (counts: UsageCounts | undefined) => (counts ? counts.prompt_tokens + counts.completion_tokens : null);

  // A token has no detail of its own, so its name is plain text rather than a link.
  const columns: ResourceColumn<ApiKey>[] = [
    { key: "name", role: "name", title: t("table.name"), width: 220, sortValue: (k) => k.name, render: (_: unknown, k: ApiKey) => <span className="inline-flex items-center gap-1">
      {k.name || "—"}
      {k.user_id === 0 && <HelpTip label={t("ownership.legacyLabel")} content={t("ownership.legacyHelp")} />}
    </span> },
    {
      key: "prefix", title: t("table.prefix"), width: 152,
      render: (_: unknown, k: ApiKey) => (
        <span className="inline-flex max-w-full flex-wrap items-center gap-x-1">
          <code className="font-mono text-body">{k.prefix}</code>
          {k.secret_version !== undefined && (
            <span className="text-fg-muted" title={t("table.secretVersion")}>v{k.secret_version}</span>
          )}
        </span>
      ),
    },
    {
      key: "status",
      title: t("table.status"),
      width: 120,
      sortValue: (k) => (k.revoked_at ? 1 : 0),
      render: (_: unknown, k: ApiKey) =>
        k.revoked_at ? (
          <Tooltip content={t("status.revokedAt", { time: formatTime(k.revoked_at) })}>
            <Badge size="sm" status="neutral" tabIndex={0}>{t("status.revoked")}</Badge>
          </Tooltip>
        ) : (
          <Badge size="sm" status="success">{t("status.active")}</Badge>
        ),
    },
    { key: "scope", title: t("table.scope"), width: 240, render: (_: unknown, k: ApiKey) => <KeyScopeCell apiKey={k} /> },
    { key: "priority", title: t("table.priority"), width: 188, render: (_: unknown, k: ApiKey) => <KeyPriorityCell apiKey={k} classes={priorityClasses} onChanged={refetch} /> },
    {
      key: "tokens_today",
      title: t("table.tokensToday"),
      width: 130,
      sortValue: (k) => tokensOf(countsFor(k)?.today),
      render: (_: unknown, k: ApiKey) => tokensCell(k, countsFor(k)?.today, "today"),
    },
    {
      key: "tokens_7d",
      title: t("table.tokens7d"),
      width: 150,
      sortValue: (k) => tokensOf(countsFor(k)?.last_7_days),
      render: (_: unknown, k: ApiKey) => tokensCell(k, countsFor(k)?.last_7_days, "7d"),
    },
    { key: "last_used", title: t("table.lastUsed"), width: 180, sortValue: (k) => k.last_used, render: (_: unknown, k: ApiKey) => formatTime(k.last_used, t("never")) },
    { key: "created_at", title: t("table.createdAt"), width: 180, sortValue: (k) => k.created_at, render: (_: unknown, k: ApiKey) => formatTime(k.created_at) },
  ];
  if (mayManage) {
    columns.push({
      key: "action",
      role: "actions",
      width: 120,
      render: (_: unknown, k: ApiKey) => (
        <span className="inline-flex items-center gap-0.5">
          {(k.revoked_at || !k.can_rotate) && (
            <TableAction icon="edit" label={t("actions.rename")} onClick={() => setRenaming(k)} />
          )}
          {k.revoked_at && k.can_enable && (
            <ConfirmPopover
              key={k.revoked_at}
              title={t("enable.confirm", { name: k.name })}
              confirmText={t("actions.enable")}
              onConfirm={async () => {
                try {
                  await api.enableApiKey(k.prefix, k.revoked_at!);
                  message.success(t("enable.success"));
                } catch (error) {
                  message.error((error as Error).message);
                } finally {
                  refetch();
                }
              }}
              trigger={<TableAction icon="check" label={t("actions.enable")} />}
            >
              {t("enable.warning")}
            </ConfirmPopover>
          )}
          {!k.revoked_at && <>
            <TableAction icon="settings" label={t("scope.edit")} aria-label={t("scope.editAria", { name: k.name })} onClick={() => setEditing(k)} />
            <ActiveKeyActions apiKey={k} onRename={() => setRenaming(k)} refetch={refetch} onSecret={onSecret} refreshUsage={usage.refetch} />
          </>}
        </span>
      ),
    });
  }

  // Integration examples use the address this page was opened from.
  const gateway = useDefaultAddress("gateway");

  return (
    <>
      <p className="mb-4 text-body text-fg-muted">{t("gateway.description")} <HelpTip content={t("gateway.help")} /></p>
      <ResourceTable<ApiKey>
        tableId="api-keys"
        toolbar={revokedCount > 0 && <Switch label={t("showRevoked", { count: revokedCount })} checked={showRevoked} onCheckedChange={setShowRevoked} />}
        toolbarExtra={mayManage && <Button variant="primary" leadingIcon={ConsoleIcon.add} onClick={() => setCreateOpen(true)}>{t("create.button")}</Button>}
        rowKey="prefix"
        columns={columns}
        data={shown}
        loading={loading}
        error={error}
        // Searches the rows in hand: the server returns every key. If the list becomes
        // paged on the server, send this as ?q= in the same change, or it searches one page.
        search={{ label: t("search"), emptyDescription: t("noMatch"), text: (k) => [k.name, k.prefix] }}
        onRefresh={refetch}
        updatedAt={updatedAt}
        emptyKind="data"
        emptyDescription={t("empty")}
      />

      <Notice className="mt-4" title={t("usage")}>
        <pre className="code-block my-1">
          {`curl ${gateway}/v1/chat/completions \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer <key>" \\
  -d '{"model":"<served_name>","messages":[{"role":"user","content":"hi"}]}'`}
        </pre>
        {t("usageBatches")} <Link to="/batches" className="text-fg-brand underline">{t("usageBatchesLink")}</Link>
      </Notice>

      <CreateModal
        open={mayManage && createOpen}
        onClose={() => setCreateOpen(false)}
        onCreated={(key) => {
          setCreateOpen(false);
          onSecret(key);
          refetch();
        }}
      />
      {mayManage && renaming && (
        <RenameModal apiKey={renaming} onClose={() => setRenaming(null)} onSaved={refetch} />
      )}
      <KeyScopeModal
        apiKey={mayManage ? editing : null}
        onClose={() => setEditing(null)}
        onSaved={() => {
          setEditing(null);
          refetch();
        }}
      />
    </>
  );
}

function ActiveKeyActions({ apiKey: k, onRename, refetch, onSecret, refreshUsage }: {
  apiKey: ApiKey;
  onRename: () => void;
  refetch: () => Promise<void>;
  onSecret: (key: string) => void;
  refreshUsage: () => void;
}) {
  const { t } = useTranslation("apikeys");
  const { t: tCommon } = useTranslation("common");
  // FeedbackHost outlives the row. Dismiss its confirmation if the key
  // disappears or the caller loses access before confirming.
  const pending = useRef<ReturnType<typeof confirm> | null>(null);
  useEffect(() => () => pending.current?.destroy(), []);
  // Close the dialog on confirmation so the other tab stays usable.
  // Keep this row busy until the new prefix has been read.
  const [rotating, setRotating] = useState(false);
  const revoke = async () => {
    try {
      await api.revokeApiKey(k.prefix);
      message.success(t("revoke.success"));
      refetch();
    } catch (error) {
      message.error(t("revoke.failed", { detail: (error as Error).message }));
    }
  };
  const rotate = async () => {
    setRotating(true);
    try {
      const result = await api.rotateApiKey(k.prefix);
      onSecret(result.key);
    } catch (error) {
      message.error(t("rotate.failed", { detail: (error as Error).message }));
    } finally {
      refreshUsage();
      await refetch();
      setRotating(false);
    }
  };
  const askToRotate = () => {
    pending.current = confirm({
      title: t("rotate.confirm", { name: k.name }),
      content: t("rotate.warning"),
      okText: t("actions.rotate"),
      okButtonProps: { danger: true },
      onOk: () => { void rotate(); },
    });
  };
  return (
    <>
      <ConfirmPopover
        destructive
        title={t("revoke.confirm", { name: k.name })}
        confirmText={t("actions.revoke")}
        cancelText={t("actions.cancel")}
        onConfirm={revoke}
        trigger={<TableAction icon="block" danger label={t("actions.revoke")} disabled={rotating} />}
      />
      {k.can_rotate && (
        <DropdownMenu>
          <DropdownTrigger render={<TableAction icon="more" label={tCommon("actions.more")} loading={rotating} disabled={rotating} />} />
          <DropdownContent align="end">
            <TableMenuItem index={0} icon={ConsoleIcon.edit} label={t("actions.rename")} onSelect={onRename} />
            <DropdownSeparator />
            <TableMenuItem index={1} icon={ConsoleIcon.refresh} label={t("actions.rotate")} onSelect={askToRotate} />
          </DropdownContent>
        </DropdownMenu>
      )}
    </>
  );
}

function RenameModal({ apiKey, onClose, onSaved }: { apiKey: ApiKey; onClose: () => void; onSaved: () => void }) {
  const { t } = useTranslation("apikeys");
  const root = useRef<HTMLFormElement>(null);
  const pending = useRef(false);
  const form = useForm<{ name: string }>({
    resolver: zodResolver(z.object({ name: z.string().trim().min(1, t("create.nameRequired")) })),
    defaultValues: { name: apiKey.name },
    shouldFocusError: false,
    mode: "onChange",
  });
  const submit = async ({ name }: { name: string }) => {
    if (pending.current) return;
    pending.current = true;
    try {
      await api.renameApiKey(apiKey.prefix, name);
      onSaved();
      onClose();
    } catch (error) {
      message.error((error as Error).message);
    } finally {
      pending.current = false;
    }
  };
  const busy = form.formState.isSubmitting;
  return (
    <Dialog open onOpenChange={(open) => { if (!open && !pending.current) onClose(); }}>
      <DialogContent nestedBackdrop closeButtonLabel={t("actions.close")} closeButtonDisabled={busy}>
        <DialogHeader><DialogTitle>{t("rename.title")}</DialogTitle></DialogHeader>
        <form ref={root} noValidate onSubmit={formSubmit(form, () => root.current, submit)}>
          <FormField control={form.control} name="name" label={t("table.name")} required>
            {(field) => <Input {...field} />}
          </FormField>
          <DialogFooter>
            <Button variant="ghost" disabled={busy} onClick={onClose}>{t("actions.cancel")}</Button>
            <Button type="submit" variant="primary" loading={busy}>{t("actions.save")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

type KeyDraft = { name: string; scope: ApiKeyScope };
const NEW_KEY: KeyDraft = { name: "", scope: ALL_DEPLOYMENTS };

function CreateModal({
  open,
  onClose,
  onCreated,
}: {
  open: boolean;
  onClose: () => void;
  onCreated: (key: string) => void;
}) {
  const { t } = useTranslation("apikeys");
  const root = useRef<HTMLFormElement>(null);
  const form = useForm<KeyDraft>({
    resolver: zodResolver(z.object({
      name: z.string().refine((name) => name.trim() !== "", t("create.nameRequired")),
      scope: scopeSchema(t),
    })),
    mode: "onChange", shouldFocusError: false, defaultValues: NEW_KEY,
  });
  const [submitting, setSubmitting] = useState(false);
  const submittingRef = useRef(false);

  const submit = async (v: KeyDraft) => {
    if (submittingRef.current) return;
    submittingRef.current = true;
    setSubmitting(true);
    try {
      const res = await api.createApiKey(v.name, scopeRequest(v.scope));
      form.reset(NEW_KEY);
      onCreated(res.key);
    } catch (e) {
      message.error(t("create.failed", { detail: (e as Error).message }));
    } finally {
      submittingRef.current = false;
      setSubmitting(false);
    }
  };
  const close = () => {
    if (submitting) return;
    form.reset(NEW_KEY);
    onClose();
  };

  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) close(); }}>
      <DialogContent size="lg" className="flex flex-col" closeButtonLabel={t("actions.close")} closeButtonDisabled={submitting}>
        <DialogHeader><DialogTitle>{t("create.title")}</DialogTitle></DialogHeader>
        <form ref={root} noValidate className="flex min-h-0 flex-col" onSubmit={formSubmit(form, () => root.current, submit)}>
          <div className="-mx-1 flex min-h-0 flex-col gap-4 overflow-y-auto px-1 pb-1">
            <FormField control={form.control} name="name" label={t("table.name")} required>
              {(field) => <Input {...field} placeholder={t("create.namePlaceholder")} />}
            </FormField>
            <FormField control={form.control} name="scope" label={t("scope.label")}>
              {(field) => <KeyScopeInput value={field.value} onChange={field.onChange} invalid={field["aria-invalid"]} describedBy={field["aria-describedby"]} />}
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
