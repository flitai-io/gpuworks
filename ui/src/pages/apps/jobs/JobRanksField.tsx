import { useId } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../../components/ui/button";
import { Checkbox } from "../../../components/ui/checkbox";
import { OptionSelect } from "../../../ui-kit/OptionSelect";
import type { AppJobOptions } from "../../../appJobsApi";
import { useAppText } from "../appDisplay";
import JobGpuField from "./JobGpuField";
import { defaultGpuChoice } from "./jobGpuChoice";
import { nodeReasonText } from "./jobNodeReason";
import { canAddRank, commonGroups, emptyRank, firstCandidate, rankCandidates, settleRanks, type RankDraft } from "./rankChoice";

/** Refusals of the server placed on the ranks: by rank, and about the ranks as a whole. */
export interface RankErrors {
  byRank: Record<number, string>;
  general?: string;
}

/**
 * JobRanksField places a run of a job that may span several nodes: an
 * ordered list of ranks, rank 0 the master, each a node and its cards. A
 * rank is offered only the nodes the server says can take it and that
 * share a network group with the other chosen ranks (rankChoice). The
 * server's refusals are shown at the rank they name. With several ranks and
 * one taking every idle card, equalize trims each such rank to the smallest
 * idle-card count instead of the server refusing different counts.
 */
export default function JobRanksField({ options, ranks, onChange, gpus, optional = false, disabled, errors, equalize = false, onEqualize, waiting = false }: {
  options: AppJobOptions;
  ranks: RankDraft[];
  onChange: (ranks: RankDraft[]) => void;
  /** The cards the job needs at least. */
  gpus: number;
  /** Cards may be picked but none is needed (the server says so: a minimum of 0). */
  optional?: boolean;
  disabled: boolean;
  errors: RankErrors;
  /** Every all_idle rank is trimmed to the smallest count (sent as equalize). */
  equalize?: boolean;
  onEqualize?: (equalize: boolean) => void;
  /** The run waits for busy cards (JobGpuField waiting). */
  waiting?: boolean;
}) {
  const { t } = useTranslation("appJobs");
  const text = useAppText();
  const equalizeID = useId();
  const offerEqualize = ranks.length > 1 && ranks.some((r) => r.gpu.mode === "all_idle") && !!onEqualize;
  const groups = ranks.length > 1 ? commonGroups(options, ranks.map((r) => r.node).filter(Boolean)) ?? [] : [];
  const groupNames = groups.map((key) => options.network_groups.find((g) => g.key === key)?.network_name || key);

  // Nodes that could run the job alone but cannot be a rank of a run over
  // several nodes, with the server's reason.
  const notRanks = options.nodes.filter((n) => n.eligible && n.multi_node_reason);
  // Nodes that cannot take the job at all, with the server's reason.
  const blocked = options.nodes.filter((n) => !n.eligible);
  const set = (next: RankDraft[]) => onChange(settleRanks(options, next));
  const add = () => set([...ranks, { node: firstCandidate(options, [...ranks, emptyRank()], ranks.length), gpu: defaultGpuChoice(gpus, options.gpus_default) }]);
  const remove = (at: number) => set(ranks.filter((_, i) => i !== at));

  return (
    <fieldset className="flex flex-col gap-3">
      <legend className="mb-2 font-semibold">{t("runForm.ranks")}</legend>
      <span className="text-label text-fg-muted">{t("runForm.ranksHint", { min: options.nodes_min, max: options.nodes_max })}</span>
      {groupNames.length > 0 && <span className="text-label text-fg-muted">{t("runForm.rankNetwork", { names: groupNames.join(", ") })}</span>}
      <ol className="flex flex-col gap-3">
        {ranks.map((rank, at) => {
          const title = at === 0 ? t("runForm.rankMaster") : t("runForm.rank", { rank: at });
          const candidates = rankCandidates(options, ranks, at);
          const node = options.nodes.find((n) => n.node_uuid === rank.node);
          const error = errors.byRank[at];
          return (
            <li key={at} className="flex flex-col gap-2 rounded-lg border border-border p-3" aria-label={title}>
              <div className="flex items-center gap-2">
                <span className="font-medium">{title}</span>
                {ranks.length > 1 && (
                  <Button variant="ghost" size="sm" className="ml-auto" disabled={disabled} onClick={() => remove(at)}
                    aria-label={t("runForm.removeRank", { rank: at })}>{t("runForm.remove")}</Button>
                )}
              </div>
              {candidates.length === 0 && !node ? (
                <span className="text-label text-fg-warning">{t("runForm.noRankNode")}</span>
              ) : (
                <OptionSelect aria-label={t("runForm.rankNode", { rank: at })} value={rank.node} disabled={disabled}
                  placeholder={t("runForm.choose")}
                  options={candidates.map((n) => ({ value: n.node_uuid, label: `${n.node_name || n.node_uuid} · ${t("runForm.nodeCards", { count: n.cards.length })}` }))}
                  onChange={(value) => set(ranks.map((r, i) => (i === at ? { node: value, gpu: defaultGpuChoice(gpus, options.gpus_default) } : r)))} />
              )}
              {(gpus > 0 || optional) && node && (
                <JobGpuField node={node} choice={rank.gpu} min={gpus} optional={optional} disabled={disabled} legend={t("runForm.rankCards", { rank: at })}
                  cardLabel={(card) => t("runForm.rankCard", { rank: at, card })} waiting={waiting}
                  onChange={(gpu) => set(ranks.map((r, i) => (i === at ? { ...r, gpu } : r)))} />
              )}
              {error && <span role="alert" className="text-label text-fg-danger">{error}</span>}
            </li>
          );
        })}
      </ol>
      {ranks.length < options.nodes_max && (
        <Button variant="secondary" size="sm" className="self-start" disabled={disabled || !canAddRank(options, ranks)} onClick={add}>
          {t("runForm.addRank")}
        </Button>
      )}
      {offerEqualize && (
        <div className="flex items-center gap-2">
          <Checkbox id={equalizeID} checked={equalize} disabled={disabled} onCheckedChange={(on) => onEqualize?.(on === true)} />
          <label htmlFor={equalizeID}>{t("form.equalize")}</label>
        </div>
      )}
      {errors.general && <span role="alert" className="text-label text-fg-danger">{errors.general}</span>}
      {blocked.length > 0 && (
        <ul className="flex flex-col gap-0.5 text-label text-fg-muted" aria-label={t("runForm.blockedNodes")}>
          {blocked.map((n) => (
            <li key={n.node_uuid}>{t("runForm.blockedNode", { node: n.node_name || n.node_uuid, reason: nodeReasonText(t, text, options, n) })}</li>
          ))}
        </ul>
      )}
      {notRanks.length > 0 && (
        <ul className="flex flex-col gap-0.5 text-label text-fg-muted" aria-label={t("runForm.notRanks")}>
          {notRanks.map((n) => (
            <li key={n.node_uuid}>{t("runForm.notRank", { node: n.node_name || n.node_uuid, reason: t(`multiNodeReason.${n.multi_node_reason}`, { defaultValue: n.multi_node_reason }) })}</li>
          ))}
        </ul>
      )}
    </fieldset>
  );
}

/** The ranks a form starts with: one, on the instance's node when it can take the run. */
export function initialRanks(options: AppJobOptions, preferNode: string): RankDraft[] {
  return [{ node: firstCandidate(options, [emptyRank()], 0, preferNode), gpu: defaultGpuChoice(options.gpus_min, options.gpus_default) }];
}
