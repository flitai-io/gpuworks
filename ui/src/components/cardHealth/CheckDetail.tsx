import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type CardCheckDetail, type CardCheckRun, type CardRef } from "../../api";
import { apiErrorText } from "../../apiError";
import CopyButton from "../CopyButton";
import { Badge, type BadgeStatus } from "../ui/badge";
import { Button } from "../ui/button";
import { Skeleton } from "../ui/skeleton";
import { Facts, type Fact } from "../../ui-kit/Facts";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import { message } from "../../ui-kit/feedback";
import { checkName, codeText, localTime, statusName } from "./text";

const stateStatus: Partial<Record<string, BadgeStatus>> = {
  pass: "success",
  warn: "warning",
  fail: "danger",
};

function Run({ title, run }: { title: string; run: CardCheckRun }) {
  const { t } = useTranslation("nodes");
  const reason = codeText(t, run.status, run.code);
  const items: Fact[] = [
    {
      key: "at",
      label: t("cardHealth.detail.at"),
      value: (
        <div className="flex flex-wrap items-center gap-2">
          <Badge size="sm" status={stateStatus[run.status] ?? "neutral"}>{statusName(t, run.status)}</Badge>
          {reason && <span>{reason}</span>}
          <span className="text-fg-muted">{localTime(run.at)}</span>
        </div>
      ),
    },
    ...(run.duration_ms
      ? [{ key: "duration", label: t("cardHealth.detail.duration"), value: `${run.duration_ms} ms` }]
      : []),
    {
      key: "evidence",
      label: t("cardHealth.detail.evidence"),
      value: run.evidence.length ? (
        run.evidence.map((f) => (
          <div key={f.name}>
            <span className="text-fg-muted">{f.name}</span> <span>{f.value}</span>
          </div>
        ))
      ) : (
        <span className="text-fg-muted">{t("cardHealth.detail.noEvidence")}</span>
      ),
    },
    ...(run.probe
      ? [{
          key: "probe",
          label: t("cardHealth.detail.probe"),
          value: (
            <div className="flex items-start gap-2">
              <code className="min-w-0 whitespace-pre-wrap break-all rounded-sm bg-surface-raised px-1.5 py-0.5">
                {run.probe.length > 160 ? `${run.probe.slice(0, 160)}…` : run.probe}
              </code>
              <CopyButton text={run.probe} label={t("cardHealth.detail.probe")} />
            </div>
          ),
        }]
      : []),
  ];
  return <Facts title={title} columns={1} framed items={items} />;
}

// CheckDetail shows what one check last did on one card, asked of the agent
// when it opens (the agent answers from memory and runs nothing). The
// runtime check can be run again from here when the server offers it.
export default function CheckDetail({
  nodeUUID,
  card,
  cardLabel,
  check,
  canRecheck,
  onRechecked,
}: {
  nodeUUID: string;
  card: CardRef;
  cardLabel: string;
  check: string;
  canRecheck?: boolean;
  onRechecked?: () => void;
}) {
  const { t } = useTranslation("nodes");
  const { t: tCommon } = useTranslation("common");
  const [detail, setDetail] = useState<CardCheckDetail>();
  const [error, setError] = useState<string>();
  const [rechecking, setRechecking] = useState(false);
  useEffect(() => {
    let live = true;
    setDetail(undefined);
    setError(undefined);
    api.cardCheckDetail(nodeUUID, card, check).then(
      (d) => live && setDetail(d),
      (err) => live && setError(apiErrorText(tCommon, err)),
    );
    return () => {
      live = false;
    };
  }, [nodeUUID, card.pcie_bdf, card.uuid, check, tCommon]);

  const recheck = async () => {
    if (rechecking) return;
    setRechecking(true);
    try {
      const d = await api.recheckCard(nodeUUID, card);
      setDetail(d);
      const last = d.last;
      if (last?.status === "pass") message.success(t("cardHealth.recheckDone"));
      else if (last?.status === "skip") message.warning(t("cardHealth.recheckSkipped", { reason: codeText(t, "skip", last.code) }));
      else message.error(t("cardHealth.recheckFailed", { reason: last?.evidence[0]?.value ?? codeText(t, "fail", last?.code) }));
      onRechecked?.();
    } catch (err) {
      message.error(apiErrorText(tCommon, err));
    } finally {
      setRechecking(false);
    }
  };

  return (
    <div className="card-check-detail">
      <div className="mb-2 flex w-full flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1">
          <span className="font-semibold">{t("cardHealth.detail.title", { card: cardLabel, check: checkName(t, check) })}</span>
          {detail?.agent_started_at && <HelpTip content={t("cardHealth.detail.agentSinceHelp", { time: localTime(detail.agent_started_at) })} />}
        </span>
        {check === "runtime" && canRecheck && (
          <Button size="sm" variant="tertiary" loading={rechecking} onClick={() => void recheck()}>
            {t("cardHealth.recheck")}
          </Button>
        )}
      </div>
      {error && <Notice tone="warning" role="alert" title={error} />}
      {!error && !detail && (
        <div aria-busy="true" className="flex flex-col gap-3 py-2">
          <Skeleton className="h-4 w-2/5" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-3/5" />
        </div>
      )}
      {detail && (
        <div className="flex w-full flex-col gap-3">
          {detail.last ? <Run title={t("cardHealth.detail.last")} run={detail.last} /> : <span className="text-fg-muted">{t("cardHealth.detail.noRuns")}</span>}
          {detail.last_ran && <Run title={t("cardHealth.detail.lastRan")} run={detail.last_ran} />}
          {detail.last_problem && <Run title={t("cardHealth.detail.lastProblem")} run={detail.last_problem} />}
        </div>
      )}
    </div>
  );
}
