import { useCallback, useEffect, useId, useState, type FormEvent, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../../components/ui/button";
import { Checkbox } from "../../../components/ui/checkbox";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../../components/ui/dialog";
import { Notice } from "../../../ui-kit/Notice";
import { Spinner } from "../../../ui-kit/Spinner";
import { APIError } from "../../../apiError";
import { formatBytes } from "../../../format";
import { appJobsApi, AppJobParamProblems, type AppJobNodeOption, type AppJobOptions, type AppJobRun } from "../../../appJobsApi";
import type { AppInstance } from "../../../appsApi";
import { appErrorText, useAppText } from "../appDisplay";
import { appProblemText } from "../AppProblems";
import JobParamField from "./JobParamField";
import JobRanksField, { initialRanks, type RankErrors } from "./JobRanksField";
import { settleRanks, spansNodes, type RankDraft } from "./rankChoice";

// Where a refusal of the server belongs on the form.
type Placed = { params: Record<string, string[]>; node?: string; cards?: string; ranks: RankErrors; general: string[] };
const NONE: Placed = { params: {}, ranks: { byRank: {} }, general: [] };

// Codes that are about the node or the cards; the options are read again after them.
const NODE_CODES = new Set(["APP_JOB_NODE_INELIGIBLE"]);
const CARD_CODES = new Set(["APP_JOB_GPUS_INVALID", "APP_JOB_CARD_BUSY"]);
const REFETCH_CODES = new Set(["APP_JOB_CARD_BUSY", "APP_JOB_NODE_INELIGIBLE"]);
// Codes about the ranks of a run over several nodes: shown at the rank they
// name (params.rank, or the rank on params.node), else beside the ranks.
const RANK_CODES = new Set(["APP_JOB_RANKS_INVALID", "APP_JOB_RANK_GPUS_MISMATCH", "APP_JOB_COMPUTE_GROUP", "APP_JOB_MULTI_NODE_VENDOR",
  "APP_JOB_CARD_BUSY", "APP_JOB_NODE_INELIGIBLE", "APP_JOB_GPUS_INVALID"]);

/** The rank a refusal names: its rank parameter, or the rank whose node it names. */
function rankOf(error: APIError, options: AppJobOptions, ranks: RankDraft[]): number | undefined {
  const raw = error.params?.rank;
  if (raw !== undefined && raw !== null && raw !== "") {
    const rank = Number(raw);
    if (Number.isInteger(rank) && rank >= 0 && rank < ranks.length) return rank;
  }
  const node = error.params?.node;
  if (typeof node !== "string" || node === "") return undefined;
  const at = ranks.findIndex((r) => options.nodes.some((n) => n.node_uuid === r.node && (n.node_name === node || n.node_uuid === node)));
  return at >= 0 ? at : undefined;
}

/** The node a form starts on: the instance's own when it can take the run, else the first that can. */
function firstNode(options: AppJobOptions, instance: Pick<AppInstance, "node_uuid">): string {
  const own = options.nodes.find((node) => node.node_uuid === instance.node_uuid && node.eligible);
  return (own ?? options.nodes.find((node) => node.eligible))?.node_uuid ?? "";
}

/** The values a form starts with: each parameter's default, or nothing. */
function initialValues(options: AppJobOptions): Record<string, string> {
  return Object.fromEntries(options.job.params.map((param) => [param.name, param.default ?? ""]));
}

function NodeChoice({ node, checked, onSelect, disabled, name }: {
  node: AppJobNodeOption; checked: boolean; onSelect: () => void; disabled: boolean; name: string;
}) {
  const { t } = useTranslation("appJobs");
  const id = useId();
  return (
    <li className="flex items-start gap-2">
      <input id={id} type="radio" name={name} className="mt-1" checked={checked} disabled={disabled || !node.eligible}
        onChange={onSelect} aria-describedby={`${id}-facts`} />
      <label htmlFor={id} className="flex min-w-0 flex-col">
        <span className="font-medium">{node.node_name || node.node_uuid}</span>
        <span id={`${id}-facts`} className={node.eligible ? "text-label text-fg-muted" : "text-label text-fg-warning"}>
          {node.eligible
            ? t("runForm.nodeCards", { count: node.cards.length })
            : t(`nodeReason.${node.reason}`, { defaultValue: node.reason })}
        </span>
      </label>
    </li>
  );
}

/**
 * AppJobRunDialog starts a run of one job against an instance. The form is
 * built from the server's job options alone: the job's parameters by type,
 * the nodes that can hold the instance's data (one that cannot, with the
 * server's reason) and the chosen node's idle cards. What is valid is the
 * server's call: a refusal is shown at the field it is about, and after a
 * card or the node turned out busy the options are read again.
 */
export default function AppJobRunDialog({ instance, job, onClose, onStarted }: {
  instance: Pick<AppInstance, "id" | "name" | "node_uuid">;
  job: string;
  onClose: () => void;
  onStarted: (run: AppJobRun) => void;
}) {
  const { t } = useTranslation("appJobs");
  const { t: tCommon } = useTranslation("common");
  const text = useAppText();
  const nodeName = useId();
  const [options, setOptions] = useState<AppJobOptions>();
  const [loadError, setLoadError] = useState<string>();
  const [values, setValues] = useState<Record<string, string>>({});
  const [node, setNode] = useState("");
  const [cards, setCards] = useState<number[]>([]);
  const [ranks, setRanks] = useState<RankDraft[]>([]);
  const [submitting, setSubmitting] = useState(false);
  const [placed, setPlaced] = useState<Placed>(NONE);
  const [refreshed, setRefreshed] = useState(false);

  // first: a fresh form (values, node); later reads keep what was entered.
  const load = useCallback(async (first: boolean) => {
    setLoadError(undefined);
    try {
      const next = await appJobsApi.options(instance.id, job);
      setOptions(next);
      if (first) {
        setValues(initialValues(next));
        setNode(firstNode(next, instance));
        setRanks(spansNodes(next) ? initialRanks(next, instance.node_uuid) : []);
      } else {
        setRanks((current) => settleRanks(next, current));
        setNode((current) => (next.nodes.some((n) => n.node_uuid === current && n.eligible) ? current : firstNode(next, instance)));
      }
      // Only cards still idle on the chosen node stay chosen.
      setCards((current) => current.filter((index) => next.nodes.some((n) => n.cards.some((c) => c.index === index))));
    } catch (cause) {
      setLoadError(appErrorText(tCommon, cause));
    }
  }, [instance, job, tCommon]);

  useEffect(() => { void load(true); }, [load]);

  const chosen = options?.nodes.find((n) => n.node_uuid === node);
  // How many cards a run needs, and whether it may hold none: the server's to say.
  const gpus = options?.gpus_min ?? 0;
  const optional = !!options?.gpus_optional;
  const multi = !!options && spansNodes(options);
  const ready = !!options && (multi
    ? ranks.length >= options.nodes_min && ranks.every((r) => r.node !== "" && (optional || r.cards.length > 0))
    : !!chosen && (optional || cards.length > 0));

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!options || !ready || submitting) return;
    setSubmitting(true);
    setPlaced(NONE);
    setRefreshed(false);
    const params = Object.fromEntries(Object.entries(values).filter(([, value]) => value !== ""));
    try {
      const sorted = (list: number[]) => [...list].sort((a, b) => a - b);
      // One rank of a job that may also run on one node is a single-node run.
      const placement = multi && (ranks.length > 1 || options.nodes_min > 1)
        ? { node_uuid: "", gpu_indexes: [], ranks: ranks.map((r) => ({ node_uuid: r.node, gpu_indexes: sorted(r.cards) })) }
        : multi
          ? { node_uuid: ranks[0].node, gpu_indexes: sorted(ranks[0].cards) }
          : { node_uuid: node, gpu_indexes: sorted(cards) };
      const run = await appJobsApi.createRun(instance.id, { job, params, ...placement });
      onStarted(run);
    } catch (cause) {
      const next: Placed = { params: {}, ranks: { byRank: {} }, general: [] };
      if (cause instanceof AppJobParamProblems) {
        for (const problem of cause.problems) {
          const name = problem.params?.param;
          const message = appProblemText(t, problem);
          if (name && options.job.params.some((p) => p.name === name)) next.params[name] = [...(next.params[name] ?? []), message];
          else next.general.push(message);
        }
        if (next.general.length === 0 && Object.keys(next.params).length === 0) next.general.push(cause.message);
      } else {
        const message = appErrorText(tCommon, cause);
        const code = cause instanceof APIError ? cause.code : "";
        if (multi && cause instanceof APIError && RANK_CODES.has(code)) {
          const rank = rankOf(cause, options, ranks);
          if (rank === undefined) next.ranks.general = message;
          else next.ranks.byRank[rank] = message;
        } else if (NODE_CODES.has(code)) next.node = message;
        else if (CARD_CODES.has(code)) next.cards = message;
        else next.general.push(message);
        if (REFETCH_CODES.has(code)) {
          await load(false);
          setRefreshed(true);
        }
      }
      setPlaced(next);
    } finally {
      setSubmitting(false);
    }
  };

  const toggleCard = (index: number, on: boolean) => {
    setCards((current) => (on ? [...current, index] : current.filter((c) => c !== index)));
    setPlaced((current) => ({ ...current, cards: undefined }));
  };

  let body: ReactNode;
  if (loadError && !options) {
    body = (
      <Notice tone="danger" role="alert" title={t("runForm.loadFailed")}
        action={<Button variant="secondary" size="sm" onClick={() => void load(true)}>{t("retry")}</Button>}>
        {loadError}
      </Notice>
    );
  } else if (!options) {
    body = <Spinner label={t("runForm.loading")} />;
  } else {
    body = (
      <>
        {text(options.job.description) && <p className="text-fg-muted">{text(options.job.description)}</p>}
        {options.job.params.length > 0 && (
          <fieldset className="flex flex-col gap-4">
            <legend className="mb-2 font-semibold">{t("runForm.params")}</legend>
            {options.job.params.map((param) => (
              <JobParamField key={param.name} param={param} value={values[param.name] ?? ""} disabled={submitting}
                errors={placed.params[param.name] ?? []}
                onChange={(value) => {
                  setValues((current) => ({ ...current, [param.name]: value }));
                  setPlaced((current) => ({ ...current, params: { ...current.params, [param.name]: [] } }));
                }} />
            ))}
          </fieldset>
        )}
        {multi ? (
          <JobRanksField options={options} ranks={ranks} gpus={gpus} optional={optional} disabled={submitting} errors={placed.ranks}
            onChange={(next) => { setRanks(next); setPlaced((current) => ({ ...current, ranks: { byRank: {} } })); }} />
        ) : (<>
        <fieldset className="flex flex-col gap-2" aria-describedby={placed.node ? `${nodeName}-error` : undefined}>
          <legend className="mb-2 font-semibold">{t("runForm.node")}</legend>
          {options.nodes.length === 0 ? (
            <Notice tone="warning" title={t("runForm.noNodes")} />
          ) : (
            <ul className="flex flex-col gap-2">
              {options.nodes.map((n) => (
                <NodeChoice key={n.node_uuid} node={n} name={nodeName} disabled={submitting} checked={n.node_uuid === node}
                  onSelect={() => { setNode(n.node_uuid); setCards([]); setPlaced((current) => ({ ...current, node: undefined, cards: undefined })); }} />
              ))}
            </ul>
          )}
          {placed.node && <span id={`${nodeName}-error`} role="alert" className="text-label text-fg-danger">{placed.node}</span>}
        </fieldset>
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-2 font-semibold">{t("runForm.cards")}</legend>
          {!chosen ? null : chosen.cards.length === 0 ? (
            <span className="text-fg-muted">{t(optional ? "runForm.noCardsOptional" : "runForm.noCards")}</span>
          ) : (
            <>
              <span className="text-label text-fg-muted">{optional ? t("runForm.cardsOptional") : t("runForm.cardsHint", { count: gpus })}</span>
              <ul className="flex flex-col gap-1.5">
                {chosen.cards.map((card) => {
                  const label = t("runForm.card", { index: card.index, name: card.name, memory: formatBytes(card.memory_bytes) });
                  return (
                    <li key={card.index}>
                      <label className="flex items-center gap-2">
                        <Checkbox checked={cards.includes(card.index)} disabled={submitting} aria-label={label}
                          onCheckedChange={(on) => toggleCard(card.index, on === true)} />
                        <span>{label}</span>
                      </label>
                    </li>
                  );
                })}
              </ul>
            </>
          )}
          {placed.cards && <span role="alert" className="text-label text-fg-danger">{placed.cards}</span>}
        </fieldset>
        </>)}
        {refreshed && <span role="status" className="text-label text-fg-muted">{t("runForm.cardsRefreshed")}</span>}
        {placed.general.length > 0 && (
          <Notice tone="danger" role="alert" title={t("runForm.failed")}>
            <ul className="flex flex-col gap-1">{placed.general.map((message, index) => <li key={index}>{message}</li>)}</ul>
          </Notice>
        )}
      </>
    );
  }

  const title = options ? text(options.job.title, options.job.name) : job;
  return (
    <Dialog open onOpenChange={(next) => { if (!next && !submitting) onClose(); }} disablePointerDismissal>
      <DialogContent closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={submitting}
        style={{ width: "min(560px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }} className="flex max-h-[calc(100dvh-32px)] flex-col">
        <DialogHeader><DialogTitle>{t("runForm.title", { job: title, instance: instance.name })}</DialogTitle></DialogHeader>
        <form noValidate onSubmit={(event) => void submit(event)} className="flex min-h-0 flex-col gap-4">
          <div className="flex min-h-0 flex-col gap-5 overflow-auto">{body}</div>
          <DialogFooter>
            <Button variant="ghost" onClick={onClose} disabled={submitting}>{tCommon("actions.cancel")}</Button>
            <Button type="submit" variant="primary" loading={submitting} disabled={!ready}>{t("runForm.submit")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
