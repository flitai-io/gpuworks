import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import CopyButton from "../components/CopyButton";
import PageHeader from "../components/PageHeader";
import ResourceTable, { type ResourceColumn } from "../components/resourceTable/ResourceTable";
import { TableAction } from "../components/resourceTable/TableAction";
import { Badge } from "../components/ui/badge";
import { Button } from "../components/ui/button";
import { ConfirmPopover } from "../ui-kit/ConfirmPopover";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { message } from "../ui-kit/feedback";
import { Notice } from "../ui-kit/Notice";
import { Spinner } from "../ui-kit/Spinner";
import { api, type Tenant, type TenantPage } from "../api";
import { apiErrorText, productMessageText } from "../apiError";
import { useConsoleActions, useDefaultAddress } from "../extensions/featureAccess";
import { formatTime } from "../i18n/datetime";
import NotFoundPage from "./NotFoundPage";
import { CreateTenantDialog, DisableTenantDialog, RenameTenantDialog } from "./tenants/TenantDialogs";

const PAGE_SIZE = 20;

/**
 * TenantsPage lists the tenants and creates, renames, disables and enables
 * them, for whoever the console manifest offers the page to
 * (tenants_available, which it gives only with tenants.manage): a platform
 * administrator, while a tenant can be created or one besides the default
 * exists (ADR 0136 decision 11.7, ADR 0100 decision 5). To anyone else the
 * address is not found, as any page not offered. Whether a tenant can be
 * created, why not, its state, and what may be done to each tenant all come
 * from the server's answer.
 */
export default function TenantsPage() {
  const { t } = useTranslation("tenants");
  const { actions, settled, manifest } = useConsoleActions();
  if (!settled) return <Spinner label={t("title")} />;
  const offered = manifest.state === "answered" && manifest.offers?.has("tenants") === true;
  if (!actions.has("tenants.manage") || !offered) return <NotFoundPage />;
  return <TenantList canReadUsers={actions.has("users.read") && manifest.offers?.has("accounts") === true} />;
}

function TenantList({ canReadUsers }: { canReadUsers: boolean }) {
  const { t } = useTranslation("tenants");
  const { t: tCommon } = useTranslation("common");
  const consoleOrigin = useDefaultAddress("console").replace(/\/+$/, "");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(PAGE_SIZE);
  const [search, setSearch] = useState("");
  const [data, setData] = useState<TenantPage>();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<Error | null>(null);
  const [reads, setReads] = useState(0);
  const [creating, setCreating] = useState(false);
  const [renaming, setRenaming] = useState<Tenant | null>(null);
  const [disabling, setDisabling] = useState<Tenant | null>(null);
  const refresh = useCallback(() => setReads((n) => n + 1), []);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    api.tenantPage(page, pageSize, search, controller.signal)
      .then((answer) => { if (!controller.signal.aborted) { setData(answer); setError(null); } })
      .catch((err: unknown) => { if (!controller.signal.aborted) setError(err instanceof Error ? err : new Error(String(err))); })
      .finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [page, pageSize, search, reads]);

  const columns: ResourceColumn<Tenant>[] = [
    { key: "name", role: "name", title: t("column.name"), width: 240, render: (_, tenant) => (
      <span className="flex min-w-0 max-w-full items-center gap-2">
        <span className="min-w-0 truncate" title={tenant.name}>{tenant.name}</span>
        {tenant.sign_in_path === "/login" && <Badge className="shrink-0" size="sm" color="gray">{t("defaultTag")}</Badge>}
      </span>
    ) },
    { key: "slug", title: t("column.slug"), width: 160, render: (_, tenant) => <code>{tenant.slug}</code> },
    { key: "sign_in_path", title: t("column.signInPage"), width: 260, render: (_, tenant) => (
      <span className="flex min-w-0 max-w-full items-center gap-1">
        <code className="min-w-0 truncate" title={tenant.sign_in_path}>{tenant.sign_in_path}</code>
        <CopyButton
          className="shrink-0"
          size="xs"
          text={() => `${consoleOrigin}${tenant.sign_in_path}`}
          label={t("copySignInUrl", { name: tenant.name })}
          success={t("signInUrlCopied")}
        />
      </span>
    ) },
    { key: "state", title: t("column.state"), width: 220, render: (_, tenant) => <TenantState tenant={tenant} /> },
    { key: "created_at", title: t("column.created"), width: 180, render: (_, tenant) => formatTime(tenant.created_at) },
    { key: "actions", role: "actions", title: t("column.actions"), width: 140, render: (_, tenant) => (
      <div className="flex gap-1">
        {canReadUsers && <TableAction icon="account" label={t("accounts")} aria-label={t("accountsOf", { name: tenant.name })} to={`/accounts?tenant_id=${tenant.id}`} />}
        {tenant.actions.can_rename && <TableAction icon="edit" label={t("rename")} aria-label={t("renameTenant", { name: tenant.name })} onClick={() => setRenaming(tenant)} />}
        {tenant.actions.can_disable && <TableAction icon="block" label={t("disable")} aria-label={t("disableTenant", { name: tenant.name })} onClick={() => setDisabling(tenant)} />}
        {tenant.actions.can_enable && (
          <ConfirmPopover
            trigger={<TableAction icon="start" label={t("enable")} aria-label={t("enableTenant", { name: tenant.name })} />}
            title={t("enableConfirm.title", { name: tenant.name })}
            confirmText={t("enable")}
            onConfirm={async () => {
              try { await api.enableTenant(tenant.id); } catch (err) { refresh(); throw new Error(apiErrorText(tCommon, err)); }
              message.success(t("enabled", { name: tenant.name }));
              refresh();
            }}
          >
            <p className="m-0 text-body text-fg-muted">{t("enableConfirm.effect")}</p>
          </ConfirmPopover>
        )}
      </div>
    ) },
  ];

  const refusal = data?.create_refusal;
  const canCreate = data?.actions.can_create === true;
  return (
    <div>
      <PageHeader
        title={t("title")}
        description={t("description")}
        extra={canCreate ? <Button variant="primary" leadingIcon={ConsoleIcon.add} onClick={() => setCreating(true)}>{t("create")}</Button> : undefined}
      />
      {refusal && <Notice tone="warning" className="mb-4" title={productMessageText(tCommon, refusal)} />}
      <ResourceTable<Tenant>
        tableId="tenants"
        rowKey="id"
        columns={columns}
        data={data?.items}
        loading={loading}
        error={error}
        errorContent={error ? <Notice tone="danger" title={t("loadFailed")} action={<Button variant="secondary" size="sm" onClick={refresh}>{tCommon("actions.retry")}</Button>}>{apiErrorText(tCommon, error)}</Notice> : undefined}
        onRefresh={refresh}
        search={{ label: t("search"), value: search, onChange: (next) => { setSearch(next); setPage(1); }, emptyDescription: t("noMatch") }}
        pagination={{ current: page, pageSize, total: data?.total ?? 0, onChange: (next, size) => { setPage(next); setPageSize(size); } }}
      />
      <CreateTenantDialog
        open={creating}
        onClose={() => setCreating(false)}
        onRefused={refresh}
        onCreated={(tenant) => {
          setCreating(false);
          message.success(t("created", { name: tenant.name, path: tenant.sign_in_path }));
          refresh();
        }}
      />
      <DisableTenantDialog
        tenant={disabling}
        onClose={() => setDisabling(null)}
        onDisabled={(tenant) => {
          setDisabling(null);
          message.success(t("disabled", { name: tenant.name }));
          refresh();
        }}
      />
      <RenameTenantDialog
        tenant={renaming}
        onClose={() => setRenaming(null)}
        onRenamed={() => {
          setRenaming(null);
          message.success(t("renamed"));
          refresh();
        }}
      />
    </div>
  );
}

/** A tenant's state as the server answers it: disabled ones say why and since when. */
function TenantState({ tenant }: { tenant: Tenant }) {
  const { t } = useTranslation("tenants");
  const state = t(`state.${tenant.state}`, { defaultValue: tenant.state });
  const badge = <Badge size="sm" status={tenant.state === "enabled" ? "success" : "danger"}>{state}</Badge>;
  if (!tenant.disable) return badge;
  return (
    <span className="flex flex-col gap-0.5">
      {badge}
      <span className="text-label text-fg-muted">
        {t("disabledSince", { reason: t(`reason.${tenant.disable.reason}`, { defaultValue: tenant.disable.reason }), time: formatTime(tenant.disable.disabled_at) })}
      </span>
    </span>
  );
}
