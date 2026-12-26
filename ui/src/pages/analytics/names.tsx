import type { ReactNode } from "react";
import type { TFunction } from "i18next";
import { Badge } from "../../components/ui/badge";
import type { DeploymentInfo, KeyInfo } from "./usageModel";

/** keyTitle names a token the way every analytics view does: a deleted one by its id, a keyless Playground, console batch or evaluation request by its user. */
export function keyTitle(t: TFunction, key: KeyInfo): { title: string; sub: string } {
  if (key.deleted) return { title: t("names.deletedKey", { id: key.id }), sub: "" };
  if (key.playground) return { title: key.userName ? t("names.playground", { user: key.userName }) : t("names.playgroundAnonymous"), sub: "" };
  if (key.batch) return { title: key.userName ? t("names.batch", { user: key.userName }) : t("names.batchAnonymous"), sub: "" };
  if (key.evaluation) return { title: key.userName ? t("names.evaluation", { user: key.userName }) : t("names.evaluationAnonymous"), sub: "" };
  if (!key.id) return { title: t("names.noKey"), sub: "" };
  return { title: key.name || key.prefix, sub: key.name ? key.prefix : "" };
}

export function deploymentTitle(t: TFunction, d: DeploymentInfo): string {
  return d.name || t("names.deploymentId", { id: d.id });
}

/** NameCell is a primary line (with tags) over a muted secondary line. */
export function NameCell({ title, sub, tags, monoSub }: { title: ReactNode; sub?: ReactNode; tags?: ReactNode; monoSub?: boolean }) {
  return (
    <div>
      <div className="flex flex-wrap items-center gap-2 font-medium"><span>{title}</span>{tags}</div>
      {sub ? <span className={`text-label text-fg-muted${monoSub ? " font-mono" : ""}`}>{sub}</span> : null}
    </div>
  );
}

export function KeyCell({ t, info }: { t: TFunction; info: KeyInfo }) {
  const { title, sub } = keyTitle(t, info);
  return <NameCell title={title} sub={sub} monoSub tags={info.revoked ? <Badge size="sm">{t("names.revoked")}</Badge> : null} />;
}

export function DeploymentCell({ t, deployment }: { t: TFunction; deployment: DeploymentInfo }) {
  return <NameCell title={deploymentTitle(t, deployment)} sub={deployment.served} tags={deployment.deleted ? <Badge size="sm" status="warning">{t("names.deletedDeployment")}</Badge> : null} />;
}
