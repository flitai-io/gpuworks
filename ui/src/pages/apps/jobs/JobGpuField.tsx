import { useId } from "react";
import { useTranslation } from "react-i18next";
import { Checkbox } from "../../../components/ui/checkbox";
import { Input } from "../../../components/ui/input";
import { formatBytes } from "../../../format";
import type { AppJobCard, AppJobNodeOption } from "../../../appJobsApi";
import { usable, usableCards, type GpuChoice, type GpuMode } from "./jobGpuChoice";

const MODES: GpuMode[] = ["all_idle", "count", "pick"];

/** What the server says about a card: idle (the job can use it), or why it cannot (vendor, memory). */
function cardState(t: (key: string, options?: Record<string, unknown>) => string, card: AppJobCard): string {
  if (!card.eligible) return t(`runForm.cardReason.${card.reason}`, { defaultValue: card.reason });
  return t("runForm.cardIdle");
}

/**
 * JobGpuField is how a run gets its cards on one node: every idle card (the
 * default), a number of them, or the cards named. Each idle card of the node
 * is listed with its memory and whether the job can use it or the reason the
 * server names (vendor, memory); only a card the server marks eligible can be
 * named. What may be used is the server's call. The server
 * applies a rule when the run starts, so the choice does not go stale while
 * the form is open.
 */
export default function JobGpuField({ node, choice, onChange, min, optional, disabled, error, legend, cardLabel, waiting = false }: {
  node: AppJobNodeOption | undefined;
  choice: GpuChoice;
  onChange: (choice: GpuChoice) => void;
  /** The cards a run holds at least (the job's), for the count's lower bound. */
  min: number;
  /** A run may hold no card. */
  optional: boolean;
  disabled: boolean;
  error?: string;
  legend: string;
  /** The accessible name of a card's checkbox, from the card's label; the card's own label by default. */
  cardLabel?: (label: string) => string;
  /**
   * The run waits for busy cards: a rule needs no idle card now, so the rules
   * are offered on a node without one and a count is not capped by them.
   */
  waiting?: boolean;
}) {
  const { t } = useTranslation("appJobs");
  const name = useId();
  if (!node) return null;
  const free = usableCards(node);
  const label = (card: AppJobCard) => t("runForm.card", { index: card.index, name: card.name, memory: formatBytes(card.memory_bytes) });
  // Named cards are idle ones; a waiting run on a node without one has only the rules.
  const modes = node.cards.length === 0 ? MODES.filter((mode) => mode !== "pick") : MODES;
  const rules = node.cards.length > 0 || (waiting && !optional);

  return (
    <fieldset className="flex flex-col gap-2" aria-describedby={error ? `${name}-error` : undefined}>
      <legend className="mb-2 font-semibold">{legend}</legend>
      {node.cards.length === 0 && (
        <span className="text-fg-muted">{t(optional ? "runForm.noCardsOptional" : "runForm.noCards")}</span>
      )}
      {rules && (
        <>
          <div role="radiogroup" aria-label={legend} className="flex flex-wrap gap-x-4 gap-y-1.5">
            {modes.map((mode) => (
              <label key={mode} className="flex items-center gap-2">
                <input type="radio" name={`${name}-mode`} checked={choice.mode === mode} disabled={disabled}
                  onChange={() => onChange({ ...choice, mode })} />
                <span>{t(`runForm.gpuRule.${mode}`)}</span>
              </label>
            ))}
          </div>
          {choice.mode === "count" && (
            <label className="flex items-center gap-2">
              <span>{t("runForm.gpuCount")}</span>
              <Input type="number" inputMode="numeric" className="w-24" value={String(choice.count)} disabled={disabled}
                min={optional ? 0 : Math.max(1, min)} max={waiting ? undefined : free.length} step={1}
                onChange={(event) => onChange({ ...choice, count: Math.max(0, Math.floor(Number(event.target.value) || 0)) })} />
            </label>
          )}
          {choice.mode === "pick" && (
            <span className="text-label text-fg-muted">{optional ? t("runForm.cardsOptional") : t("runForm.cardsHint", { count: min })}</span>
          )}
          {node.cards.length > 0 && <ul aria-label={t("runForm.cardList")} className="flex flex-col gap-1.5">
            {node.cards.map((card) => {
              const text = label(card);
              return (
                <li key={card.index} className="flex flex-wrap items-center gap-2">
                  {choice.mode === "pick" ? (
                    <label className="flex items-center gap-2">
                      <Checkbox checked={choice.cards.includes(card.index)} disabled={disabled || !usable(card)} aria-label={cardLabel ? cardLabel(text) : text}
                        onCheckedChange={(on) => onChange({ ...choice, cards: on === true ? [...choice.cards, card.index] : choice.cards.filter((index) => index !== card.index) })} />
                      <span>{text}</span>
                    </label>
                  ) : <span>{text}</span>}
                  <span className={usable(card) ? "text-label text-fg-muted" : "text-label text-fg-warning"}>{cardState(t, card)}</span>
                </li>
              );
            })}
          </ul>}
        </>
      )}
      {error && <span id={`${name}-error`} role="alert" className="text-label text-fg-danger">{error}</span>}
    </fieldset>
  );
}
