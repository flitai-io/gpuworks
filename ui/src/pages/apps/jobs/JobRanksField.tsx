import { useTranslation } from "react-i18next";
import { Button } from "../../../components/ui/button";
import { Checkbox } from "../../../components/ui/checkbox";
import { OptionSelect } from "../../../ui-kit/OptionSelect";
import { formatBytes } from "../../../format";
import type { AppJobOptions } from "../../../appJobsApi";
import { canAddRank, commonGroups, firstCandidate, rankCandidates, settleRanks, type RankDraft } from "./rankChoice";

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
 * server's refusals are shown at the rank they name.
 */
export default function JobRanksField({ options, ranks, onChange, gpus, optional = false, disabled, errors }: {
  options: AppJobOptions;
  ranks: RankDraft[];
  onChange: (ranks: RankDraft[]) => void;
  /** The cards the job needs at least. */
  gpus: number;
  /** Cards may be picked but none is needed (the server says so: a minimum of 0). */
  optional?: boolean;
  disabled: boolean;
  errors: RankErrors;
}) {
  const { t } = useTranslation("appJobs");
  const groups = ranks.length > 1 ? commonGroups(options, ranks.map((r) => r.node).filter(Boolean)) ?? [] : [];
  const groupNames = groups.map((key) => options.network_groups.find((g) => g.key === key)?.network_name || key);

  // Nodes that could run the job alone but cannot be a rank of a run over
  // several nodes, with the server's reason.
  const notRanks = options.nodes.filter((n) => n.eligible && n.multi_node_reason);
  const set = (next: RankDraft[]) => onChange(settleRanks(options, next));
  const add = () => set([...ranks, { node: firstCandidate(options, [...ranks, { node: "", cards: [] }], ranks.length), cards: [] }]);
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
                  onChange={(value) => set(ranks.map((r, i) => (i === at ? { node: value, cards: [] } : r)))} />
              )}
              {(gpus > 0 || optional) && node && (
                node.cards.length === 0 ? <span className="text-label text-fg-muted">{t(optional ? "runForm.noCardsOptional" : "runForm.noCards")}</span> : (
                  <>
                    <span className="text-label text-fg-muted">
                      {at === 0 ? (optional ? t("runForm.cardsOptional") : t("runForm.cardsHint", { count: gpus })) : t("runForm.rankCardsHint", { count: ranks[0].cards.length || gpus })}
                    </span>
                    <ul className="flex flex-wrap gap-x-4 gap-y-1.5">
                      {node.cards.map((card) => {
                        const label = t("runForm.card", { index: card.index, name: card.name, memory: formatBytes(card.memory_bytes) });
                        const on = rank.cards.includes(card.index);
                        return (
                          <li key={card.index}>
                            <label className="flex items-center gap-2">
                              <Checkbox checked={on} disabled={disabled} aria-label={t("runForm.rankCard", { rank: at, card: label })}
                                onCheckedChange={(next) => set(ranks.map((r, i) => (i !== at ? r
                                  : { ...r, cards: next === true ? [...r.cards, card.index] : r.cards.filter((c) => c !== card.index) })))} />
                              <span>{label}</span>
                            </label>
                          </li>
                        );
                      })}
                    </ul>
                  </>
                )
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
      {errors.general && <span role="alert" className="text-label text-fg-danger">{errors.general}</span>}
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
  return [{ node: firstCandidate(options, [{ node: "", cards: [] }], 0, preferNode), cards: [] }];
}
