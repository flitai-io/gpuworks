import type { RefObject } from "react";
import { useTranslation } from "react-i18next";
import type { LogEntry } from "../../api";
import { Button } from "../../components/ui/button";
import { formatTimeSec } from "../../i18n/datetime";
import { NumberInput } from "../../ui-kit/NumberInput";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { HighlightedLine, levelColor } from "./logResults";

export interface LogContextState {
  anchor: LogEntry;
  count: number;
  rows: LogEntry[];
  matchIndex: number;
}

const CONTEXT_PRESETS = [5, 10, 20, 50, 100];

export function LogContextPanel({
  context,
  contextN,
  tokens,
  onCountChange,
  onClose,
  panelRef,
  rowsRef,
  matchRef,
}: {
  context: LogContextState;
  contextN: number | undefined;
  tokens: string[];
  onCountChange: (n: number | undefined) => void;
  onClose: () => void;
  panelRef: RefObject<HTMLDivElement | null>;
  rowsRef: RefObject<HTMLDivElement | null>;
  matchRef: RefObject<HTMLDivElement | null>;
}) {
  const { t } = useTranslation("logs");
  return (
    <div
      ref={panelRef}
      data-testid="log-context-panel"
      className="border-b border-border border-l-2 border-l-brand bg-surface-base px-3 py-2.5 font-sans"
    >
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-label font-medium text-fg-default">
            {t("search.contextTitle", { count: context.count })}
          </span>
          <span className="text-label text-fg-subtle">{t("search.contextLines")}</span>
          <OptionSelect
            size="sm"
            className="w-[90px]"
            aria-label={t("search.contextLines")}
            value={CONTEXT_PRESETS.includes(contextN ?? 0) ? String(contextN) : undefined}
            placeholder={t("search.contextCustom")}
            onChange={(v) => onCountChange(Number(v))}
            options={CONTEXT_PRESETS.map((n) => ({ value: String(n), label: `± ${n}` }))}
          />
          <NumberInput
            size="sm"
            className="w-24"
            aria-label={t("search.contextCustom")}
            min={1}
            max={1000}
            value={contextN ?? null}
            onChange={(v) => {
              const n = typeof v === "number" ? v : undefined;
              if (n != null && (n < 1 || n > 1000)) return;
              onCountChange(n);
            }}
          />
        </div>
        <Button variant="tertiary" size="sm" onClick={onClose}>{t("search.contextClose")}</Button>
      </div>
      <div
        ref={rowsRef}
        data-testid="log-context-rows"
        className="relative max-h-[320px] overflow-auto rounded-md border border-border bg-surface-floating font-mono text-body text-fg-default"
        style={{ lineHeight: "var(--line-height-code)" }}
      >
        {context.rows.map((row, i) => (
          <div
            key={`${row.member ?? ""}-${row.time_ms}-${row.id}`}
            ref={i === context.matchIndex ? matchRef : undefined}
            data-testid={i === context.matchIndex ? "log-context-match" : undefined}
            className={`flex gap-3 border-b border-border-subtle border-l-[3px] px-2 py-0.5 whitespace-pre-wrap break-all last:border-b-0 ${i === context.matchIndex ? "border-l-warning-border bg-warning-surface-subtle" : "border-l-transparent"}`}
          >
            <span className="flex-none text-fg-subtle">{formatTimeSec(row.time_ms)}</span>
            <span style={{ color: levelColor(row.level) || undefined }}>
              <HighlightedLine line={row.line} tokens={i === context.matchIndex ? tokens : []} />
            </span>
          </div>
        ))}
      </div>
    </div>
  );
}
