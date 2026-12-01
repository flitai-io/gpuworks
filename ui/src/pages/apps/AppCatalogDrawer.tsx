import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { DetailList, DetailListItem, DetailListLabel, DetailListValue } from "../../components/ui/detail-list";
import DetailDrawer from "../../components/detail/DetailDrawer";
import DetailSection from "../../components/detail/DetailSection";
import { formatTime } from "../../i18n/datetime";
import type { AppCatalogEntry, AppJob, AppJobParam } from "../../appsApi";
import { AppCatalogTags } from "./AppCatalogCard";
import { useAppText } from "./appDisplay";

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
 * One job of the app: what it does, the cards a run holds and its
 * parameters, with its actions (running it) beside the title.
 */
export function AppJobCard({ job, actions }: { job: AppJob; actions?: ReactNode }) {
  const { t } = useTranslation("apps");
  const text = useAppText();
  const title = text(job.title, job.name);
  return (
    <section aria-label={title} className="flex flex-col gap-2 rounded-xl border border-border-subtle p-3">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-semibold">{title}</span>
        <code className="text-label text-fg-muted">{job.name}</code>
        <Badge status="neutral">{job.gpus > 0 ? t("jobs.gpus", { count: job.gpus }) : t("jobs.cpuOnly")}</Badge>
        {actions && <span className="ml-auto">{actions}</span>}
      </div>
      {text(job.description) && <p className="text-fg-muted">{text(job.description)}</p>}
      {job.params.length === 0 ? (
        <span className="text-label text-fg-muted">{t("jobs.noParams")}</span>
      ) : (
        <ul aria-label={t("jobs.params")} className="flex flex-col gap-1.5">
          {job.params.map((param) => (
            <li key={param.name} className="flex min-w-0 flex-col">
              <span>
                <code>{param.name}</code>
                {text(param.title) && <span className="ml-2">{text(param.title)}</span>}
                {param.required && <Badge status="warning" className="ml-2">{t("jobs.required")}</Badge>}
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
 * AppCatalogDrawer shows one installed app: what it is, how it is opened and
 * what it needs, its views and its jobs. A job is run against one of the
 * app's instances (its data); with none, create one first.
 */
export default function AppCatalogDrawer({ entry, open, onClose, onCreate, runnableInstances, onRunJob }: {
  entry: AppCatalogEntry | undefined;
  open: boolean;
  onClose: () => void;
  onCreate: () => void;
  /** How many of the app's instances the server lets run jobs. */
  runnableInstances: number;
  /** Runs a job: against the one instance, or after choosing one. */
  onRunJob: (job: AppJob) => void;
}) {
  const { t } = useTranslation("apps");
  const { t: tJobs } = useTranslation("appJobs");
  const text = useAppText();
  if (!entry) return <DetailDrawer open={false} onClose={onClose} title="" />;
  const title = text(entry.title, entry.name);
  return (
    <DetailDrawer
      open={open}
      onClose={onClose}
      title={title}
      subtitle={<code>{entry.name}</code>}
      extra={<Button variant="primary" onClick={onCreate}>{t("catalog.create")}</Button>}
      tabs={[
        {
          key: "overview",
          label: t("catalog.overview"),
          children: (
            <div className="flex flex-col gap-6">
              <p>{text(entry.description)}</p>
              <AppCatalogTags entry={entry} />
              <DetailList>
                <DetailListItem><DetailListLabel>{t("catalog.source")}</DetailListLabel><DetailListValue>{t(`source.${entry.source}`, { defaultValue: entry.source })}</DetailListValue></DetailListItem>
                <DetailListItem><DetailListLabel>{t("catalog.trust")}</DetailListLabel><DetailListValue>{entry.trusted ? t("catalog.trusted") : t("catalog.untrusted")}</DetailListValue></DetailListItem>
                <DetailListItem><DetailListLabel>{t("catalog.entry")}</DetailListLabel><DetailListValue>{t(`entryMode.${entry.entry_mode}`, { defaultValue: entry.entry_mode })}</DetailListValue></DetailListItem>
                <DetailListItem><DetailListLabel>{t("catalog.residentLabel")}</DetailListLabel><DetailListValue>{entry.resident ? t("catalog.resident") : t("catalog.jobsOnly")}</DetailListValue></DetailListItem>
                {entry.data && (
                  <DetailListItem><DetailListLabel>{t("catalog.dataLabel")}</DetailListLabel><DetailListValue>{t(`dataPrefer.${entry.data.prefer}`, { defaultValue: entry.data.prefer })}{entry.data.allow_local ? ` · ${t("catalog.localAllowed")}` : ""}</DetailListValue></DetailListItem>
                )}
                <DetailListItem><DetailListLabel>{t("catalog.instancesLabel")}</DetailListLabel><DetailListValue>{entry.instances}</DetailListValue></DetailListItem>
                <DetailListItem><DetailListLabel>{t("catalog.updated")}</DetailListLabel><DetailListValue>{formatTime(entry.updated_at)}</DetailListValue></DetailListItem>
              </DetailList>
              {entry.views.length > 0 && (
                <DetailSection title={t("catalog.views")}>
                  <ul className="flex flex-col gap-1">
                    {entry.views.map((view) => <li key={view.key}>{text(view.label, view.key)} <code className="text-label text-fg-muted">{view.path}</code></li>)}
                  </ul>
                </DetailSection>
              )}
            </div>
          ),
        },
        {
          key: "jobs",
          label: t("catalog.jobsTab"),
          count: entry.jobs.length,
          children: entry.jobs.length === 0 ? (
            <p className="text-fg-muted">{t("jobs.none")}</p>
          ) : (
            <div className="flex flex-col gap-3">
              {runnableInstances === 0 && <p className="text-fg-muted">{tJobs("pickInstance.none")}</p>}
              {entry.jobs.map((job) => (
                <AppJobCard key={job.name} job={job} actions={(
                  <Button variant="primary" size="sm" disabled={runnableInstances === 0}
                    aria-label={tJobs("jobs.runAria", { job: text(job.title, job.name) })} onClick={() => onRunJob(job)}>{tJobs("jobs.run")}</Button>
                )} />
              ))}
            </div>
          ),
        },
      ]}
    />
  );
}
