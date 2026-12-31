import { useCallback, useEffect, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import PageHeader from "../components/PageHeader";
import ResourceTable, { type ResourceColumn } from "../components/resourceTable/ResourceTable";
import { TableAction, TableMenuItem } from "../components/resourceTable/TableAction";
import { UserMFATag } from "../components/mfa/UserMFAAdmin";
import { useSessionUser } from "../components/sessionUser";
import { Badge } from "../components/ui/badge";
import { Button } from "../components/ui/button";
import { DropdownContent, DropdownMenu, DropdownTrigger } from "../components/ui/dropdown";
import { ConfirmPopover } from "../ui-kit/ConfirmPopover";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { confirm, message } from "../ui-kit/feedback";
import { Notice } from "../ui-kit/Notice";
import { OptionSelect } from "../ui-kit/OptionSelect";
import { Spinner } from "../ui-kit/Spinner";
import { api, type ManagedUser, type Tenant, type UserPage } from "../api";
import { apiErrorText } from "../apiError";
import { useConsoleActions } from "../extensions/featureAccess";
import { formatTime } from "../i18n/datetime";
import NotFoundPage from "./NotFoundPage";
import { CreateAccountDialog, DisplayNameDialog, LockAccountDialog, ResetPasswordDialog } from "./accounts/AccountDialogs";
import { AccountIdentitiesDialog } from "./accounts/AccountIdentitiesDialog";
import { ComputeContainerQuotaDialog } from "./accounts/ComputeContainerQuotaDialog";

const PAGE_SIZE = 20;

function parseTenantParam(raw: string | null): number | undefined {
  if (!raw || !/^[1-9][0-9]*$/.test(raw)) return undefined;
  const n = Number(raw);
  return Number.isSafeInteger(n) && n > 0 ? n : undefined;
}

/**
 * AccountsPage lists accounts of the caller's tenant (or, for a platform
 * administrator when multi-tenancy is offered, any tenant chosen by tenant_id)
 * and manages roles, access state, passwords, MFA resets, API keys and
 * external identity links (ADR 0085, ADR 0100, ADR 0135, ADR 0136, ADR 0143).
 * Every capability is decided by the server (manifest actions + DTO actions).
 */
export default function AccountsPage() {
  const { t } = useTranslation("accounts");
  const { actions, settled, manifest } = useConsoleActions();
  if (!settled) return <Spinner label={t("title")} />;
  const offered = manifest.state === "answered" && manifest.offers?.has("accounts") === true;
  if (!actions.has("users.read") || !offered) return <NotFoundPage />;
  const canManage = actions.has("users.manage");
  const showTenants = actions.has("tenants.manage") && manifest.state === "answered" && manifest.offers?.has("tenants") === true;
  return <AccountList canManage={canManage} canSetQuota={canManage && actions.has("compute_containers.read")} showTenants={showTenants} />;
}

function AccountList({ canManage, canSetQuota, showTenants }: { canManage: boolean; canSetQuota: boolean; showTenants: boolean }) {
  const { t } = useTranslation("accounts");
  const { t: tCommon } = useTranslation("common");
  const { t: tAuth } = useTranslation("auth");
  const sessionUser = useSessionUser();
  const [searchParams, setSearchParams] = useSearchParams();
  const ownTenantId = sessionUser?.tenant?.id ?? 1;
  const queryTenantId = showTenants ? parseTenantParam(searchParams.get("tenant_id")) : undefined;
  const selectedTenantId = queryTenantId ?? ownTenantId;
  // Omit ?tenant_id= for the caller's own tenant; non-platform-admins must
  // never send it (ADR 0136 decision 2).
  const apiTenantId = showTenants && selectedTenantId !== ownTenantId ? selectedTenantId : undefined;

  const [tenants, setTenants] = useState<Tenant[]>([]);
  const [tenantsError, setTenantsError] = useState("");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(PAGE_SIZE);
  const [data, setData] = useState<UserPage>();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<Error | null>(null);
  const [reads, setReads] = useState(0);

  const [creating, setCreating] = useState(false);
  const [editingName, setEditingName] = useState<ManagedUser | null>(null);
  const [resettingPassword, setResettingPassword] = useState<ManagedUser | null>(null);
  const [quotaFor, setQuotaFor] = useState<ManagedUser | null>(null);
  const [locking, setLocking] = useState<ManagedUser | null>(null);
  const [identitiesFor, setIdentitiesFor] = useState<ManagedUser | null>(null);

  const refresh = useCallback(() => setReads((n) => n + 1), []);

  useEffect(() => {
    if (!showTenants) { setTenants([]); setTenantsError(""); return; }
    const controller = new AbortController();
    api.tenants(controller.signal)
      .then((res) => { setTenants(res.items); setTenantsError(""); })
      .catch((err: unknown) => { if (!controller.signal.aborted) setTenantsError(apiErrorText(tCommon, err)); });
    return () => controller.abort();
  }, [showTenants, tCommon]);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    api.userPage(page, pageSize, apiTenantId, controller.signal)
      .then((answer) => { setData(answer); setError(null); })
      .catch((err: unknown) => { if (!controller.signal.aborted) setError(err instanceof Error ? err : new Error(String(err))); })
      .finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [page, pageSize, apiTenantId, reads]);

  const selectTenant = (value: string) => {
    const next = parseTenantParam(value);
    setPage(1);
    const params = new URLSearchParams(searchParams);
    if (next === undefined || next === ownTenantId) params.delete("tenant_id");
    else params.set("tenant_id", String(next));
    setSearchParams(params, { replace: true });
  };

  const confirmAction = (opts: { title: string; effect: string; okText: string; danger?: boolean; run: () => Promise<void> }) => {
    confirm({
      title: opts.title,
      content: <p className="m-0 text-body text-fg-muted">{opts.effect}</p>,
      okText: opts.okText,
      okButtonProps: opts.danger ? { danger: true } : undefined,
      onOk: async () => {
        try { await opts.run(); } catch (err) { throw new Error(apiErrorText(tCommon, err)); }
        refresh();
      },
    });
  };

  const columns: ResourceColumn<ManagedUser>[] = [
    {
      key: "account", role: "name", title: t("column.account"), width: 260,
      render: (_, user) => (
        <div className="flex flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-medium text-fg-default">{user.display_name || user.username}</span>
            {user.local_admin && <Badge>{t("localAdmin")}</Badge>}
          </div>
          {user.display_name && <code className="text-label text-fg-muted">{user.username}</code>}
        </div>
      ),
    },
    {
      key: "role", title: t("column.role"), width: 130,
      render: (_, user) => t(`role.${user.role}`, { defaultValue: user.role }),
    },
    {
      key: "state", title: t("column.state"), width: 220,
      render: (_, user) => <AccountState user={user} />,
    },
    {
      key: "api_keys", title: t("column.apiKeys"), width: 120,
      render: (_, user) => {
        const count = user.api_keys_active ?? 0;
        if (count > 0 && user.api_keys_usable === false) return t("keysPaused", { count });
        return String(count);
      },
    },
    {
      key: "created_at", title: t("column.created"), width: 180,
      render: (_, user) => (user.created_at ? formatTime(user.created_at) : "—"),
    },
    {
      key: "actions", role: "actions", title: t("column.actions"), width: 220,
      render: (_, user) => {
        const menuItems: { key: string; label: string; danger?: boolean; onSelect: () => void }[] = [
          { key: "identities", label: t("action.identities"), onSelect: () => setIdentitiesFor(user) },
          // Quotas are set within the caller's own tenant.
          ...(canSetQuota && apiTenantId === undefined ? [{ key: "quota", label: t("action.computeContainerQuota"), onSelect: () => setQuotaFor(user) }] : []),
        ];
        if (canManage) {
          menuItems.push({ key: "displayName", label: t("action.displayName"), onSelect: () => setEditingName(user) });
          if (!user.local_admin) {
            menuItems.push({ key: "resetPassword", label: t("action.resetPassword"), onSelect: () => setResettingPassword(user) });
          }
          if (user.actions.can_lock) {
            menuItems.push({ key: "lock", label: t("action.lock"), onSelect: () => setLocking(user) });
          }
          if (user.actions.can_unlock) {
            menuItems.push({
              key: "unlock", label: t("action.unlock"),
              onSelect: () => confirmAction({
                title: t("unlockConfirm.title", { username: user.username }),
                effect: t("unlockConfirm.effect"),
                okText: t("action.unlock"),
                run: async () => { await api.unlockUser(user.id, apiTenantId); message.success(t("unlocked", { username: user.username })); },
              }),
            });
          }
          if (user.actions.can_disable) {
            menuItems.push({
              key: "disable", label: t("action.disable"), danger: true,
              onSelect: () => confirmAction({
                title: t("disableConfirm.title", { username: user.username }),
                effect: t("disableConfirm.effect"),
                okText: t("action.disable"),
                danger: true,
                run: async () => { await api.disableUser(user.id, apiTenantId); message.success(t("disabled", { username: user.username })); },
              }),
            });
          }
          if (user.actions.can_enable) {
            menuItems.push({
              key: "enable", label: t("action.enable"),
              onSelect: () => confirmAction({
                title: t("enableConfirm.title", { username: user.username }),
                effect: t("enableConfirm.effect"),
                okText: t("action.enable"),
                run: async () => { await api.enableUser(user.id, apiTenantId); message.success(t("enabled", { username: user.username })); },
              }),
            });
          }
          if (user.actions.can_revoke_api_keys) {
            menuItems.push({
              key: "revokeKeys", label: t("action.revokeAPIKeys"), danger: true,
              onSelect: () => confirmAction({
                title: t("revokeKeysConfirm.title", { username: user.username }),
                effect: t("revokeKeysConfirm.effect"),
                okText: t("action.revokeAPIKeys"),
                danger: true,
                run: async () => {
                  const res = await api.revokeUserAPIKeys(user.id, apiTenantId);
                  message.success(t("keysRevoked", { count: res.revoked, username: user.username }));
                },
              }),
            });
          }
          if (user.actions.can_reset_mfa) {
            menuItems.push({
              key: "resetMFA", label: t("action.resetMFA"),
              onSelect: () => confirmAction({
                title: tAuth("mfa.admin.resetTitle", { username: user.username }),
                effect: tAuth("mfa.admin.resetBody"),
                okText: tAuth("mfa.admin.resetConfirm"),
                danger: true,
                run: async () => { await api.resetUserMFA(user.id, apiTenantId); message.success(tAuth("mfa.admin.resetDone", { username: user.username })); },
              }),
            });
          }
        }
        return (
          <div className="flex items-center gap-1">
            {canManage && user.actions.can_grant_admin && (
              <ConfirmPopover
                trigger={<TableAction label={t("grantAdmin")} aria-label={t("grantAdminFor", { username: user.username })} />}
                title={t("grantAdminConfirm.title", { username: user.username })}
                confirmText={t("grantAdmin")}
                onConfirm={async () => {
                  try { await api.grantUserAdmin(user.id, apiTenantId); } catch (err) { throw new Error(apiErrorText(tCommon, err)); }
                  message.success(t("grantedAdmin", { username: user.username }));
                  refresh();
                }}
              >
                <p className="m-0 text-body text-fg-muted">{t("grantAdminConfirm.effect")}</p>
              </ConfirmPopover>
            )}
            {canManage && user.actions.can_revoke_admin && (
              <ConfirmPopover
                trigger={<TableAction label={t("revokeAdmin")} aria-label={t("revokeAdminFor", { username: user.username })} />}
                title={t("revokeAdminConfirm.title", { username: user.username })}
                confirmText={t("revokeAdmin")}
                onConfirm={async () => {
                  try { await api.revokeUserAdmin(user.id, apiTenantId); } catch (err) { throw new Error(apiErrorText(tCommon, err)); }
                  message.success(t("revokedAdmin", { username: user.username }));
                  refresh();
                }}
              >
                <p className="m-0 text-body text-fg-muted">{t("revokeAdminConfirm.effect")}</p>
              </ConfirmPopover>
            )}
            <DropdownMenu>
              <DropdownTrigger render={<TableAction icon="more" label={tCommon("actions.more")} aria-label={t("moreActions", { username: user.username })} />} />
              <DropdownContent align="end">
                {menuItems.map((item, index) => <TableMenuItem key={item.key} index={index} label={item.label} danger={item.danger} onSelect={item.onSelect} />)}
              </DropdownContent>
            </DropdownMenu>
          </div>
        );
      },
    },
  ];

  const tenantOptions = tenants.map((item) => ({ value: String(item.id), label: `${item.name} (${item.slug})` }));
  return (
    <div>
      <PageHeader
        title={t("title")}
        extra={canManage ? <Button variant="primary" leadingIcon={ConsoleIcon.add} onClick={() => setCreating(true)}>{t("create")}</Button> : undefined}
      />
      {showTenants && (
        <div className="mb-4 flex flex-wrap items-center gap-3">
          <label htmlFor="accounts-tenant-select" className="text-label text-fg-default">{t("tenantLabel")}</label>
          <div className="w-64">
            <OptionSelect
              id="accounts-tenant-select"
              aria-label={t("tenantLabel")}
              value={String(selectedTenantId)}
              options={tenantOptions}
              onChange={selectTenant}
              disabled={tenantOptions.length === 0}
            />
          </div>
          {tenantsError && <span role="alert" className="text-body text-fg-danger">{t("tenantLoadFailed")}</span>}
        </div>
      )}
      {/* No table search: GET /api/v1/users is read a page at a time and takes no q. */}
      <ResourceTable<ManagedUser>
        tableId="accounts"
        rowKey="id"
        columns={columns}
        data={data?.items}
        loading={loading}
        error={error}
        errorContent={error ? <Notice tone="danger" title={t("loadFailed")} action={<Button variant="secondary" size="sm" onClick={refresh}>{tCommon("actions.retry")}</Button>}>{error.message}</Notice> : undefined}
        onRefresh={refresh}
        pagination={{ current: page, pageSize, total: data?.total ?? 0, onChange: (next, size) => { setPage(next); setPageSize(size); } }}
      />
      {quotaFor && <ComputeContainerQuotaDialog user={quotaFor} onClose={() => setQuotaFor(null)} onSaved={() => message.success(t("quotaDialog.saved", { username: quotaFor.username }))} />}
      <CreateAccountDialog
        open={creating}
        tenantId={apiTenantId}
        onClose={() => setCreating(false)}
        onCreated={(user) => {
          setCreating(false);
          message.success(t("created", { username: user.username }));
          refresh();
        }}
      />
      <DisplayNameDialog
        user={editingName}
        tenantId={apiTenantId}
        onClose={() => setEditingName(null)}
        onSaved={() => {
          setEditingName(null);
          message.success(t("displayNameSaved"));
          refresh();
        }}
      />
      <ResetPasswordDialog
        user={resettingPassword}
        tenantId={apiTenantId}
        onClose={() => setResettingPassword(null)}
        onReset={(user) => {
          setResettingPassword(null);
          message.success(t("passwordReset", { username: user.username }));
          refresh();
        }}
      />
      <LockAccountDialog
        user={locking}
        tenantId={apiTenantId}
        onClose={() => setLocking(null)}
        onLocked={(user) => {
          setLocking(null);
          message.success(t("locked", { username: user.username }));
          refresh();
        }}
      />
      <AccountIdentitiesDialog
        user={identitiesFor}
        tenantId={apiTenantId}
        canManage={canManage}
        onClose={() => setIdentitiesFor(null)}
      />
    </div>
  );
}

function AccountState({ user }: { user: ManagedUser }) {
  const { t } = useTranslation("accounts");
  const state = t(`state.${user.state}`, { defaultValue: user.state });
  return (
    <div className="flex flex-col gap-1">
      <div className="flex flex-wrap items-center gap-2">
        <span>{state}</span>
        <UserMFATag methods={user.mfa_methods} />
      </div>
      {user.lock && (
        <span className="text-label text-fg-muted">
          {t("lockedSince", { reason: t(`reason.${user.lock.reason}`, { defaultValue: user.lock.reason }), time: formatTime(user.lock.locked_at) })}
          {user.lock.until ? ` · ${t("lockedUntil", { time: formatTime(user.lock.until) })}` : ""}
        </span>
      )}
      {!user.lock && user.disabled_at && (
        <span className="text-label text-fg-muted">{t("disabledSince", { time: formatTime(user.disabled_at) })}</span>
      )}
    </div>
  );
}
