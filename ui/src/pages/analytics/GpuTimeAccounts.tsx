import { useTranslation } from "react-i18next";
import type { GPUTimeAccount } from "../../analyticsApi";
import { DASH } from "./format";
import { NameCell } from "./names";
import Panel from "./Panel";
import StatsTable, { type StatsColumn } from "./StatsTable";

/** GpuTimeAccounts is the card time by account; it names the tenants once there is more than one. */
export default function GpuTimeAccounts({ accounts }: { accounts: GPUTimeAccount[] }) {
  const { t } = useTranslation("analytics");
  if (accounts.length === 0) return null;
  const tenants = new Set(accounts.map((a) => a.tenant_id)).size > 1;
  const account = (a: GPUTimeAccount) => {
    if (a.user_id === 0) return t("names.noOwner");
    return a.user_deleted ? t("names.deletedAccount", { id: a.user_id }) : a.user_name;
  };
  const hours = (key: "deployment_gpu_hours" | "compute_container_gpu_hours" | "gpu_hours" | "whole_gpu_hours", title: string): StatsColumn<GPUTimeAccount> =>
    ({ key, title, compare: (a, b) => a[key] - b[key], render: (a) => a[key].toFixed(1) });
  const figures = [
    hours("deployment_gpu_hours", t("gpuTime.accounts.deployments")),
    hours("compute_container_gpu_hours", t("names.computeContainers")),
    hours("gpu_hours", t("gpuTime.accounts.total")),
    hours("whole_gpu_hours", t("gpuTime.table.wholeHours")),
  ];
  const columns: StatsColumn<GPUTimeAccount>[] = [
    { key: "account", title: t("gpuTime.accounts.account"), width: 240, compare: (a, b) => account(a).localeCompare(account(b)), render: (a) => <NameCell title={account(a)} /> },
    ...(tenants ? [{ key: "tenant", title: t("gpuTime.accounts.tenant"), width: 200, compare: (a: GPUTimeAccount, b: GPUTimeAccount) => a.tenant_name.localeCompare(b.tenant_name), render: (a: GPUTimeAccount) => a.tenant_name }] : []),
    ...figures,
  ];
  const sum = (key: "deployment_gpu_hours" | "compute_container_gpu_hours" | "gpu_hours" | "whole_gpu_hours") => accounts.reduce((n, a) => n + a[key], 0).toFixed(1);
  return (
    <Panel flush title={t("gpuTime.accounts.title")}>
      <StatsTable<GPUTimeAccount>
        label={t("gpuTime.accounts.title")}
        columns={columns}
        rows={accounts}
        rowKey={(a) => `${a.tenant_id}/${a.user_id}`}
        sortBy="gpu_hours"
        minWidth={800}
        totals={[t("table.total"), ...(tenants ? [DASH] : []), sum("deployment_gpu_hours"), sum("compute_container_gpu_hours"), sum("gpu_hours"), sum("whole_gpu_hours")]}
      />
    </Panel>
  );
}
