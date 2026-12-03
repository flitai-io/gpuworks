import { useTranslation } from "react-i18next";
import type { AppJob } from "../../../appsApi";
import { capabilityTitle } from "../AppCatalogCapabilities";

/** The capability keys (apps capability.<key>) of what a run of the job reaches, in the order shown. */
export function jobReaches(job: Pick<AppJob, "gateway" | "calls" | "platform" | "rdma" | "privileged">): string[] {
  const out: string[] = [];
  if (job.gateway) out.push("gateway");
  if (job.calls) out.push("calls");
  for (const api of job.platform) out.push(`platform.${api}`);
  if (job.rdma) out.push("rdma");
  if (job.privileged) out.push("privileged");
  return out;
}

/**
 * JobRunNotes says what a run of the job will be able to do, as the app
 * declares it and the instance was granted (the deployed models, other apps'
 * APIs, the platform APIs, RDMA devices, a privileged container), and how it
 * is stopped: SIGTERM, then SIGKILL after the job's cancel grace.
 */
export default function JobRunNotes({ job, cancelGraceSeconds }: {
  job: Pick<AppJob, "gateway" | "calls" | "platform" | "rdma" | "privileged">;
  cancelGraceSeconds: number;
}) {
  const { t } = useTranslation("appJobs");
  const reaches = jobReaches(job).map((key) => capabilityTitle(t, key));
  return (
    <ul className="flex flex-col gap-0.5 text-label text-fg-muted" aria-label={t("form.notes")}>
      {reaches.length > 0 && <li>{t("form.reaches", { names: reaches.join(" · ") })}</li>}
      <li>{t("form.cancelGrace", { count: cancelGraceSeconds })}</li>
    </ul>
  );
}
