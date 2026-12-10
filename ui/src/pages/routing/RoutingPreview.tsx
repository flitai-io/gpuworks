import { useState } from "react";
import { useTranslation } from "react-i18next";

import type { GatewayRoutingPreview, RoutingJudgement } from "../../api";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../components/ui/table";

/** What a slow replica rule would do with one deployment's replicas now. */
export function DeploymentJudgements({ replicas, names }: { replicas: RoutingJudgement[]; names: Map<string, string> }) {
  const { t } = useTranslation("routing");
  return (
    <figure className="m-0 flex flex-col gap-1">
      <figcaption className="text-body text-fg-muted">{t("preview.deploymentTitle")}</figcaption>
      <ul className="m-0 flex list-none flex-col gap-1 p-0">
        {replicas.map((j) => (
          <li key={j.instance_uuid} className="flex flex-wrap justify-between gap-3 text-body" data-slow={j.slow || undefined}>
            <span>{names.get(j.instance_uuid) ?? j.instance_uuid.slice(0, 8)}</span>
            <span className={j.slow ? "text-fg-warning tabular-nums" : "text-fg-muted tabular-nums"}>
              {!j.compared ? t("preview.notCompared") : j.slow ? t("preview.slowRow", { ttft: j.ttft_ms, ratio: j.ratio, keep: j.keep_percent }) : t("preview.row", { ttft: j.ttft_ms, ratio: j.ratio })}
            </span>
          </li>
        ))}
      </ul>
    </figure>
  );
}

/** What the platform's slow replica rule would do to the caller's deployments now. */
export function PlatformImpact({ preview }: { preview: GatewayRoutingPreview }) {
  const { t } = useTranslation("routing");
  const [open, setOpen] = useState(false);
  return (
    <figure className="m-0 flex flex-col gap-1">
      <figcaption className="text-body text-fg-muted">{t("preview.platformTitle")}</figcaption>
      <p className="m-0 text-body">
        {preview.slow.length > 0
          ? t("preview.platformSummary", { deployments: preview.deployments, replicas: preview.slow.length })
          : t("preview.platformNone", { deployments: preview.deployments })}
      </p>
      {preview.slow.length > 0 && (
        <span><Button size="sm" variant="ghost" onClick={() => setOpen(true)}>{t("preview.showAffected")}</Button></span>
      )}
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent closeButtonLabel={t("dialog.close")} style={{ width: "min(640px, calc(100vw - 32px))" }} className="flex flex-col gap-4">
          <DialogHeader><DialogTitle>{t("preview.affectedTitle")}</DialogTitle></DialogHeader>
          <Table aria-label={t("preview.affectedTitle")}>
            <TableHeader>
              <TableRow>
                <TableHead>{t("columns.deployment")}</TableHead>
                <TableHead>{t("columns.instance")}</TableHead>
                <TableHead>{t("columns.ttft")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {preview.slow.map((j) => (
                <TableRow key={j.instance_uuid}>
                  <TableCell>{j.deployment}</TableCell>
                  <TableCell>{j.instance_uuid.slice(0, 12)}</TableCell>
                  <TableCell className="tabular-nums">{t("preview.slowRow", { ttft: j.ttft_ms, ratio: j.ratio, keep: j.keep_percent })}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </DialogContent>
      </Dialog>
    </figure>
  );
}
