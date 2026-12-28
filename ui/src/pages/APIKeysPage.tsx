import { TableAction } from "@/components/resourceTable/TableAction";
import { useRef, useState } from "react";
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
import { Input } from "../components/ui/input";
import { Switch } from "../ui-kit/Switch";
import { Tooltip } from "../components/ui/tooltip";
import { ConfirmPopover } from "../ui-kit/ConfirmPopover";
import { message } from "../ui-kit/feedback";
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
  // A create can finish after access is withdrawn. Its one-time result is kept
  // outside the platform tab so it stays visible until the user dismisses it.
  const [platformSecret, setPlatformSecret] = useState<string | null>(null);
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
          <TabPanel value="inference" keepMounted><InferenceKeys /></TabPanel>
          {platformShown && <TabPanel value="platform" keepMounted><PlatformTokensCard onCreated={setPlatformSecret} /></TabPanel>}
        </Tabs>
      ) : platformShown && (
        <>
          <h2 className="mb-2 text-body font-semibold">{t("platform.title")}</h2>
          <PlatformTokensCard onCreated={setPlatformSecret} />
        </>
      )}
      <SecretModal secret={platformSecret} onClose={() => setPlatformSecret(null)} />
    </>
  );
}

function InferenceKeys() {
  const { t, i18n } = useTranslation("apikeys");
  const language = i18n.resolvedLanguage ?? "en";
  const { data, refetch, loading, error, updatedAt } = usePolling<List<ApiKey>>(api.apiKeys, 15000);
  const [createOpen, setCreateOpen] = useState(false);
  const [secret, setSecret] = useState<string | null>(null);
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
  const usageByPrefix = new Map((usage.data?.items ?? []).map((u) => [u.prefix, u]));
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
          ? <Link to={`/analytics/usage?keyPrefix=${encodeURIComponent(k.prefix)}&range=${range}`} aria-label={t("tokens.open", { tokens: text, name: k.name })}>{text}</Link>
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
    { key: "prefix", title: t("table.prefix"), width: 180, render: (_: unknown, k: ApiKey) => <code className="font-mono text-body">{k.prefix}</code> },
    {
      key: "status",
      title: t("table.status"),
      width: 160,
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
    { key: "priority", title: t("table.priority"), width: 220, render: (_: unknown, k: ApiKey) => <KeyPriorityCell apiKey={k} classes={priorityClasses} onChanged={refetch} /> },
    {
      key: "tokens_today",
      title: t("table.tokensToday"),
      width: 130,
      sortValue: (k) => tokensOf(usageByPrefix.get(k.prefix)?.today),
      render: (_: unknown, k: ApiKey) => tokensCell(k, usageByPrefix.get(k.prefix)?.today, "today"),
    },
    {
      key: "tokens_7d",
      title: t("table.tokens7d"),
      width: 150,
      sortValue: (k) => tokensOf(usageByPrefix.get(k.prefix)?.last_7_days),
      render: (_: unknown, k: ApiKey) => tokensCell(k, usageByPrefix.get(k.prefix)?.last_7_days, "7d"),
    },
    { key: "last_used", title: t("table.lastUsed"), width: 180, sortValue: (k) => k.last_used, render: (_: unknown, k: ApiKey) => formatTime(k.last_used, t("never")) },
    { key: "created_at", title: t("table.createdAt"), width: 180, sortValue: (k) => k.created_at, render: (_: unknown, k: ApiKey) => formatTime(k.created_at) },
  ];
  if (mayManage) {
    columns.push({
      key: "action",
      role: "actions",
      width: 110,
      render: (_: unknown, k: ApiKey) =>
        k.revoked_at ? null : (
          <span className="inline-flex items-center gap-0.5">
            <TableAction icon="edit" label={t("scope.edit")} aria-label={t("scope.editAria", { name: k.name })} onClick={() => setEditing(k)} />
            <ConfirmPopover
              destructive
              title={t("revoke.confirm", { name: k.name })}
              confirmText={t("actions.revoke")}
              cancelText={t("actions.cancel")}
              onConfirm={async () => {
                try {
                  await api.revokeApiKey(k.prefix);
                  message.success(t("revoke.success"));
                  refetch();
                } catch (e) {
                  message.error(t("revoke.failed", { detail: (e as Error).message }));
                }
              }}
              trigger={<TableAction icon="block" danger label={t("actions.revoke")} />}
            />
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
          setSecret(key);
          refetch();
        }}
      />
      <SecretModal secret={secret} onClose={() => setSecret(null)} />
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
