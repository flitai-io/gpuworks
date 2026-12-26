import ResourceTable from "../components/resourceTable/ResourceTable";
import { useIcon } from "../lib/icon-context";
import { Segmented } from "../ui-kit/Segmented";
import { Tooltip } from "../components/ui/tooltip";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "../components/ui/dialog";
import { Alert, Tag } from "../pages/DeploymentControls";
import { Button } from "../components/ui/button";
import AIAssistant from "../components/AIAssistant";
import DeploymentDetailNotice from "./DeploymentDetailNotice";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  api,
  type Deployment,
  type DeploymentCandidate,
  type DeploymentCandidates,
  type DeploymentCandidateStatus,
  type ScheduleMessage,
} from "../api";
import { apiErrorText } from "../apiError";
import { systemLabelName, systemLabelValue } from "../components/SystemLabelTags";
import { reasonWithFirst, scheduleText } from "./deploy/deploySchedule";
import { PreparationLabel } from "./DeploymentPreparation";
import { isModelFileReady } from "../storageTypes";

const PAGE_SIZE = 50;

type ClosestNode = { node?: string; name?: string; reason?: ScheduleMessage };

// RequirementTags shows a deployment's node requirements, one tag per key with
// its alternatives: as the node pages show them when the server described the
// values (a node or network by name, a value no node carries flagged), else
// as key=value; "any node" when it states none.
export function RequirementTags({ dep }: { dep: Deployment }) {
  const { t } = useTranslation("deployments");
  const { t: tNodes } = useTranslation("nodes");
  const entries = Object.entries(dep.node_requirements ?? {});
  if (entries.length === 0) return <span className="text-fg-muted">{t("detail.placement.noRequirements")}</span>;
  const described = new Map((dep.node_requirement_labels ?? []).map((label) => [`${label.key}=${label.value}`, label]));
  return (
    <div className="inline-flex items-center gap-1 flex-wrap">
      {entries.map(([key, values]) => {
        const labels = values.map((value) => described.get(`${key}=${value}`));
        if (labels.some((label) => !label)) return <Tag className="deployment-requirement-tag" key={key}>{`${key}=${values.join(" | ")}`}</Tag>;
        const missing = labels.some((label) => label!.nodes === 0);
        const name = key.startsWith("gpuworks.ai/") ? systemLabelName(key, tNodes) : key;
        const shown = labels.map((label) => {
          const text = systemLabelValue(label!, tNodes);
          return label!.nodes === 0 ? `${text} (${t("detail.placement.noNode")})` : text;
        });
        return (
          <Tooltip key={key} content={`${key}=${values.join(" | ")}`}>
            <span className="inline-flex min-w-0"><Tag className="deployment-requirement-tag" color={missing ? "warning" : undefined}>{`${name}: ${shown.join(" | ")}`}</Tag></span>
          </Tooltip>
        );
      })}
    </div>
  );
}

// A failed model preparation is the known cause of the replicas not starting,
// exactly as a copy still running is: the scheduler's reason describes a
// launch it refused BEFORE the copy failed, so presenting it as the
// explanation points the operator at the wrong thing (a full GPU is not why a
// copy hit "permission denied").
const preparationFailedReason = "MODEL_PREPARATION_FAILED";

// PlacementStatusAlert says how many of an ordinary deployment's replicas
// wait for a node, why (the controller's latest reason and the closest
// nodes), and opens the live candidate table.
export function PlacementStatusAlert({ dep }: { dep: Deployment }) {
  const { t, i18n } = useTranslation("deployments");
  const { t: tDeploy } = useTranslation("deploy");
  const [open, setOpen] = useState(false);
  const status = dep.placement_status;
  if (!status || status.unscheduled <= 0 || dep.pd) return null;
  // A disk block needs operator action even while another model is preparing.
  const diskFull = dep.model_progress?.find((item) => !isModelFileReady(item.state) && item.preparation?.reason === "MODEL_CACHE_DISK_FULL");
  const preparing = diskFull ? undefined : dep.model_progress?.find((item) => !isModelFileReady(item.state) && item.preparation && ["downloading", "syncing", "checking", "copying", "verifying", "installing", "evicting"].includes(item.preparation.phase));
  // A preparation that FAILED reports phase "waiting" with a reason, so it is
  // not "preparing" any more - but it is still the reason no replica starts.
  const failed = diskFull || preparing ? undefined : dep.model_progress?.find((item) => !isModelFileReady(item.state) && item.preparation?.reason === preparationFailedReason);
  const blocked = diskFull ?? failed;
  const render = (value: ScheduleMessage) => scheduleText(tDeploy, value);
  const reason = !preparing && !blocked && status.reason ? render(reasonWithFirst(status.reason, render)) : "";
  const closest = preparing || blocked ? [] : (status.reason?.params?.closest as ClosestNode[] | undefined) ?? [];
  const at = !preparing && !blocked && status.at ? new Date(status.at).toLocaleString(i18n.language) : "";
  const headline = diskFull
    ? t("detail.placement.diskFull", { count: status.unscheduled })
    : failed ? t("detail.placement.preparationFailed", { count: status.unscheduled })
    : t(preparing ? "detail.placement.preparingModel" : "detail.placement.waiting", { count: status.unscheduled });
  return (
    <>
      <DeploymentDetailNotice
        type={failed ? "error" : preparing && !preparing.preparation?.reason ? "info" : "warning"}
        message={headline}
        description={(preparing || blocked || reason || closest.length > 0 || at) && (
          <div className="inline-flex flex-col gap-1" style={{ width: "100%" }}>
            {preparing && <span><PreparationLabel item={preparing} /></span>}
            {blocked && <span><PreparationLabel item={blocked} /></span>}
            {/* The agent's own words: the part that says whether a retry can work. */}
            {blocked?.message && <span className="font-mono">{blocked.message}</span>}
            {failed && <span className="text-fg-muted">{t("preparation.noAutoRetry")}</span>}
            {reason && <span>{reason}</span>}
            {closest.length > 0 && (
              <div>
                <span className="text-fg-muted">{t("detail.placement.closest")}</span>
                <ul style={{ margin: "4px 0 0", paddingInlineStart: 20 }}>
                  {closest.map((item) => (
                    <li key={item.node ?? item.name}>
                      <span className="font-semibold">{item.name ?? item.node}</span>
                      {item.reason ? ` — ${render(item.reason)}` : ""}
                    </li>
                  ))}
                </ul>
              </div>
            )}
            {at && <span className="text-fg-muted" style={{ fontSize: "var(--font-size-label)" }}>{t("detail.placement.recorded", { time: at })}</span>}
          </div>
        )}
        action={
          <>
            <Button variant="tertiary" size="sm" onClick={() => setOpen(true)}>{t("detail.placement.view")}</Button>
            <AIAssistant task="deployment.unscheduled" subject={{ kind: "deployment", id: dep.id, label: dep.name }} buttonType="tertiary" />
          </>
        }
      />
      {open && <CandidatesModal dep={dep} onClose={() => setOpen(false)} />}
    </>
  );
}

const statusColor: Record<DeploymentCandidateStatus, string> = {
  room: "green",
  busy: "orange",
  unmet: "default",
  cordoned: "orange",
  offline: "red",
};

// CandidatesModal is the cluster as the deployment's next replica sees it,
// one server page at a time: a thousand nodes are never loaded at once.
export function CandidatesModal({ dep, onClose }: { dep: Deployment; onClose: () => void }) {
  const { t } = useTranslation("deployments");
  const { t: tCommon } = useTranslation("common");
  const { t: tDeploy } = useTranslation("deploy");
  const [filter, setFilter] = useState<DeploymentCandidateStatus | "all">("all");
  const [page, setPage] = useState(1);
  const [data, setData] = useState<DeploymentCandidates | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    api
      .deploymentCandidates(dep.id, {
        status: filter === "all" ? undefined : filter,
        offset: (page - 1) * PAGE_SIZE,
        limit: PAGE_SIZE,
      })
      .then((result) => {
        if (cancelled) return;
        setData(result);
        setError("");
      })
      .catch((err: unknown) => {
        if (!cancelled) setError(apiErrorText(tCommon, err));
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [dep.id, filter, page, tCommon]);

  // Keep direct page selection and five-page jumps for large clusters.
  const Previous = useIcon("chevron-left");
  const Next = useIcon("chevron-right");
  const pages = Math.ceil((data?.total ?? 0) / PAGE_SIZE);
  const current = Math.min(page, pages);
  const first = Math.max(1, Math.min(current - 2, pages - 4));
  const numbers = pages <= 7 ? Array.from({ length: pages }, (_, i) => i + 1)
    : [...new Set([1, first, first + 1, first + 2, first + 3, first + 4, pages])];
  const counts = data?.counts;
  const options = (["all", "room", "busy", "unmet", "cordoned", "offline"] as const).map((value) => ({
    value,
    label:
      value === "all"
        ? `${t("detail.placement.status.all")} ${data?.nodes ?? ""}`.trim()
        : `${t(`detail.placement.status.${value}`)} ${counts?.[value] ?? ""}`.trim(),
  }));

  return (
    <Dialog open onOpenChange={open => { if (!open) onClose(); }}>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} className="flex flex-col" style={{ width: 860, maxWidth: "calc(100vw - 32px)" }}>
        <DialogHeader><DialogTitle>{t("detail.placement.candidates")}</DialogTitle></DialogHeader>
        <div className="flex min-h-0 flex-col gap-2 overflow-auto" style={{ width: "100%" }}>
          <div className="inline-flex items-center gap-1 flex-wrap">
            <span className="text-fg-muted">{t("detail.placement.requirements")}:</span>
            <RequirementTags dep={dep} />
            {dep.placement_strategy && <Tag color="blue">{t(`detail.placement.strategy.${dep.placement_strategy}`, { defaultValue: dep.placement_strategy })}</Tag>}
          </div>
          <Segmented label={t("detail.placement.view")}
            options={options}
            value={filter}
            onChange={(value) => {
              setFilter(value as DeploymentCandidateStatus | "all");
              setPage(1);
            }}
          />
          {error && <Alert type="error" showIcon message={t("detail.placement.loadFailed", { detail: error })} />}
          <ResourceTable<DeploymentCandidate> embedded tableId="deployment-candidates"
            rowKey="uuid"
            loading={loading}
            data={data?.items ?? []}
            pagination={false}
            columns={[
              { title: t("detail.placement.columns.rank"), key: "rank", dataIndex: "rank", width: 64, render: (rank?: number) => rank ?? "—" },
              { title: t("detail.placement.columns.node"), key: "name", dataIndex: "name", width: 150, render: (_, row) => <span title={row.name}>{row.name}</span> },
              {
                title: t("detail.placement.columns.status"),
                key: "status", dataIndex: "status", width: 108,
                render: (value: DeploymentCandidateStatus) => <Tag color={statusColor[value]}>{t(`detail.placement.status.${value}`)}</Tag>,
              },
              { title: t("detail.placement.columns.replicas"), key: "replicas", dataIndex: "replicas", width: 96 },
              {
                title: t("detail.placement.columns.gpus"),
                key: "gpus",
                width: 120,
                render: (_: unknown, row: DeploymentCandidate) => `${row.free_gpus} / ${row.gpus}`,
              },
              { title: t("detail.placement.columns.model"), key: "model", dataIndex: "model", width: 96, render: (value: string) => t(`detail.placement.model.${value}`) },
              {
                title: t("detail.placement.columns.detail"),
                key: "detail", width: 220,
                className: "whitespace-normal break-words",
                render: (_: unknown, row: DeploymentCandidate) => (row.reason ? scheduleText(tDeploy, row.reason) : (row.detail ?? "")),
              },
            ]}
          />
          {pages > 0 && (
            <nav className="flex flex-wrap items-center justify-end gap-1" aria-label={tCommon("resourceTable.pageSummary", { current, count: pages })}>
              <Button iconOnly variant="tertiary" size="sm" aria-label={tCommon("resourceTable.previousPage")} disabled={loading || current === 1} onClick={() => setPage(current - 1)}>
                <Previous aria-hidden />
              </Button>
              {numbers.map((number, index) => {
                const jump = number === pages ? Math.min(pages, current + 5) : Math.max(1, current - 5);
                return (
                  <span key={number} className="inline-flex gap-1">
                    {index > 0 && number > numbers[index - 1] + 1 && (
                      <Button size="sm" disabled={loading} variant="ghost" aria-label={tCommon("resourceTable.pageSummary", { current: jump, count: pages })} onClick={() => setPage(jump)}>…</Button>
                    )}
                    <Button size="sm" disabled={loading} variant={number === current ? "primary" : "tertiary"} title={String(number)}
                      aria-current={number === current ? "page" : undefined} onClick={() => setPage(number)}>{number}</Button>
                  </span>
                );
              })}
              <Button iconOnly variant="tertiary" size="sm" aria-label={tCommon("resourceTable.nextPage")} disabled={loading || current === pages} onClick={() => setPage(current + 1)}>
                <Next aria-hidden />
              </Button>
            </nav>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
