import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { DetailList, DetailListItem, DetailListLabel, DetailListValue } from "../../components/ui/detail-list";
import DetailDrawer from "../../components/detail/DetailDrawer";
import DetailSection from "../../components/detail/DetailSection";
import { confirm } from "../../ui-kit/feedback";
import { formatTime } from "../../i18n/datetime";
import type { AppCatalogEntry, AppJob, AppJobParam } from "../../appsApi";
import AppAdvanced from "./AppCatalogAdvanced";
import AppCapabilityList from "./AppCatalogCapabilities";
import { useAppText } from "./appDisplay";
import { vendorName } from "../../vendorName";
import { TermHelp } from "./TermHelp";

/** A job parameter's bounds and default as the app file declares them, e.g. "int · 1–64 · default 8". */
function ParamFacts({ param }: { param: AppJobParam }) {
  const { t } = useTranslation("apps");
  const parts = [t(`paramType.${param.type}`, { defaultValue: param.type })];
  if (param.min !== null || param.max !== null) parts.push(t("jobs.range", { min: param.min ?? "−∞", max: param.max ?? "∞" }));
  if (param.options.length > 0) parts.push(param.options.join(" / "));
  if (param.default !== null) parts.push(t("jobs.default", { value: param.default }));
  return <span className="text-label text-fg-muted">{parts.join(" · ")}</span>;
}

/**
 * What a job's runs reach through their node endpoint, as the server lists
 * it: the inference gateway, other apps' APIs, the platform APIs it names.
 */
function JobEndpointUses({ job }: { job: AppJob }) {
  const { t } = useTranslation("apps");
  const platform = job.platform ?? [];
  if (!job.gateway && !job.calls && platform.length === 0) return null;
  return (
    <div aria-label={t("jobs.endpointUses")} role="group" className="flex flex-wrap items-center gap-2">
      {job.gateway && <Badge status="neutral">{t("jobs.usesGateway")}</Badge>}
      {job.calls && <Badge status="neutral">{t("jobs.usesCalls")}</Badge>}
      {platform.length > 0 && (
        <Badge status="neutral">{t("jobs.usesPlatform", { apis: platform.map((api) => t(`jobs.platformApi.${api}`, { defaultValue: api })).join(", ") })}</Badge>
      )}
    </div>
  );
}

/**
 * One job of the app: what it does, the cards a run holds, how long a
 * canceled run has to stop, what its runs reach through the node endpoint
 * and its parameters, with its actions (running it) beside the title. A
 * parameter with a default is not marked required: the run starts without it.
 */
export function AppJobCard({ job, actions }: { job: AppJob; actions?: ReactNode }) {
  const { t } = useTranslation("apps");
  const { t: tCommon } = useTranslation("common");
  const text = useAppText();
  const title = text(job.title, job.name);
  const vendors = job.gpu_vendors.map((vendor) => vendorName(vendor, tCommon));
  return (
    <section aria-label={title} className="flex flex-col gap-2 rounded-xl border border-border-subtle p-3">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-semibold">{title}</span>
        <code className="text-label text-fg-muted">{job.name}</code>
        <Badge status="neutral">{job.gpus > 0 ? t("jobs.gpus", { count: job.gpus }) : t("jobs.cpuOnly")}</Badge>
        {vendors.length > 0 && <Badge status="neutral">{t("jobs.vendors", { vendors: vendors.join(" / ") })}</Badge>}
        {job.gpu_min_memory_gib > 0 && <Badge status="neutral">{t("jobs.minMemory", { gib: job.gpu_min_memory_gib })}</Badge>}
        {job.privileged && <Badge status="warning">{t("jobs.privileged")}</Badge>}
        {job.rdma && <Badge status="neutral">{t("jobs.rdma")}</Badge>}
        {typeof job.cancel_grace_seconds === "number" && <Badge status="neutral">{t("jobs.cancelGrace", { seconds: job.cancel_grace_seconds })}</Badge>}
        {actions && <span className="ml-auto">{actions}</span>}
      </div>
      {text(job.description) && <p className="text-fg-muted">{text(job.description)}</p>}
      <JobEndpointUses job={job} />
      {job.params.length === 0 ? (
        <span className="text-label text-fg-muted">{t("jobs.noParams")}</span>
      ) : (
        <ul aria-label={t("jobs.params")} className="flex flex-col gap-1.5">
          {job.params.map((param) => (
            <li key={param.name} className="flex min-w-0 flex-col">
              <span>
                <code>{param.name}</code>
                {text(param.title) && <span className="ml-2">{text(param.title)}</span>}
                {param.type === "model" && <Badge status="info" className="ml-2">{t("jobs.modelParam")}</Badge>}
                {param.required && param.default === null && <Badge status="warning" className="ml-2">{t("jobs.required")}</Badge>}
              </span>
              <ParamFacts param={param} />
              {text(param.description) && <span className="text-label text-fg-muted">{text(param.description)}</span>}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

/**
 * AppCatalogDrawer shows one installed app: what it is, how it is opened
 * and what it needs, the permissions it holds (an imported app's can be
 * changed from here), its interfaces and jobs. Deleting the app is here, at
 * the bottom, so it is not one click from a card.
 */
export default function AppCatalogDrawer({ entry, open, onClose, onCreate, onChangeGrants, onVersions, onDelete }: {
  entry: AppCatalogEntry | undefined;
  open: boolean;
  onClose: () => void;
  onCreate: () => void;
  /** Opens the dialog that changes an app's grants: the parts the server says are editable. */
  onChangeGrants: (entry: AppCatalogEntry) => void;
  /** Opens the app's kept versions; absent where versions are not offered. */
  onVersions?: (entry: AppCatalogEntry) => void;
  /** Deletes the app; a refusal is thrown and shows in the confirmation. */
  onDelete: (entry: AppCatalogEntry) => Promise<unknown>;
}) {
  const { t } = useTranslation("apps");
  const text = useAppText();
  if (!entry) return <DetailDrawer open={false} onClose={onClose} title="" />;
  const title = text(entry.title, entry.name);
  const apis = entry.apis ?? [];
  const pages = entry.pages ?? [];
  const capabilities = entry.capabilities ?? [];
  const askDelete = () => confirm({
    title: t("catalog.deleteTitle", { app: title }),
    content: <p>{t("catalog.deleteContent")}</p>,
    okText: t("actions.delete"),
    okButtonProps: { danger: true },
    onOk: () => onDelete(entry),
  });
  return (
    <DetailDrawer
      open={open}
      onClose={onClose}
      title={title}
      subtitle={<code>{entry.name}</code>}
      extra={<Button variant="primary" onClick={onCreate}>{t("catalog.create")}</Button>}
    >
      <div className="flex flex-col gap-6">
        <p>{text(entry.description)}</p>
        <DetailList>
          <DetailListItem><DetailListLabel>{t("catalog.source")}</DetailListLabel><DetailListValue>{t(`source.${entry.source}`, { defaultValue: entry.source })}</DetailListValue></DetailListItem>
          <DetailListItem><DetailListLabel>{t("catalog.entry")} <TermHelp term="entryMode" /></DetailListLabel><DetailListValue>{t(`entryMode.${entry.entry_mode}`, { defaultValue: entry.entry_mode })}</DetailListValue></DetailListItem>
          <DetailListItem><DetailListLabel>{t("catalog.residentLabel")}</DetailListLabel><DetailListValue>{entry.resident ? t("catalog.resident") : t("catalog.jobsOnly")}</DetailListValue></DetailListItem>
          {entry.data && (
            <DetailListItem><DetailListLabel>{t("catalog.dataLabel")}</DetailListLabel><DetailListValue>{t(`dataPrefer.${entry.data.prefer}`, { defaultValue: entry.data.prefer })}{entry.data.allow_local ? ` · ${t("catalog.localAllowed")}` : ""}</DetailListValue></DetailListItem>
          )}
          <DetailListItem><DetailListLabel>{t("catalog.instancesLabel")}</DetailListLabel><DetailListValue>{entry.instances}</DetailListValue></DetailListItem>
          {entry.version !== undefined && (
            <DetailListItem><DetailListLabel>{t("versions.label")}</DetailListLabel><DetailListValue>
              <span className="flex flex-wrap items-center gap-2">
                <span>{entry.version || t("versions.none")}</span>
                {entry.origin && <span className="text-fg-muted">{t(`versions.origin.${entry.origin}`, { defaultValue: entry.origin, repository: entry.repository ?? "" })}</span>}
                {entry.update_available && <Badge status="info">{t("versions.updateAvailable", { version: entry.update_available.version })}</Badge>}
                {onVersions && <Button variant="secondary" size="sm" onClick={() => onVersions(entry)}>{t("versions.open", { count: entry.versions_kept ?? 1 })}</Button>}
              </span>
            </DetailListValue></DetailListItem>
          )}
        </DetailList>
        {capabilities.length > 0 && (
          <DetailSection title={t("catalog.permissions")} extra={<TermHelp term="permission" />}>
            <div className="flex flex-col gap-3">
              <AppCapabilityList capabilities={capabilities} />
              {(entry.grants_editable || entry.storage_mounts_editable) && (
                <Button variant="secondary" size="sm" className="self-start" onClick={() => onChangeGrants(entry)}>{t("catalog.changeGrants")}</Button>
              )}
            </div>
          </DetailSection>
        )}
        {entry.views.length > 0 && (
          <DetailSection title={t("catalog.views")}>
            <ul className="flex flex-col gap-1">
              {entry.views.map((view) => <li key={view.key}>{text(view.label, view.key)} <code className="text-label text-fg-muted">{view.path}</code></li>)}
            </ul>
          </DetailSection>
        )}
        {apis.length > 0 && (
          <DetailSection title={t("catalog.apis")}>
            <ul className="flex flex-col gap-1">
              {apis.map((api) => <li key={api.name}>{text(api.title, api.name)} <code className="text-label text-fg-muted">{api.methods.join(" ")} {api.path}</code></li>)}
            </ul>
          </DetailSection>
        )}
        {pages.length > 0 && (
          <DetailSection title={t("catalog.pages")}>
            <ul className="flex flex-col gap-1">
              {pages.map((page) => <li key={page.key}>{text(page.title, page.key)} <code className="text-label text-fg-muted">{page.path}</code></li>)}
            </ul>
          </DetailSection>
        )}
        <DetailSection title={t("catalog.jobsTitle")} extra={<TermHelp term="job" />}>
          {entry.jobs.length === 0 ? (
            <p className="text-fg-muted">{t("jobs.none")}</p>
          ) : (
            <div className="flex flex-col gap-3">
              {entry.jobs.map((job) => <AppJobCard key={job.name} job={job} />)}
            </div>
          )}
        </DetailSection>
        <AppAdvanced>
          <span className="text-fg-muted">{t("catalog.updated")} {formatTime(entry.updated_at)}</span>
        </AppAdvanced>
        {entry.removable && (
          <div>
            <Button variant="destructive" onClick={askDelete}>{t("catalog.delete")}</Button>
          </div>
        )}
      </div>
    </DetailDrawer>
  );
}
