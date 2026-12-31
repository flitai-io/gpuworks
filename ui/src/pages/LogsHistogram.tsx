import { useTranslation } from "react-i18next";
import type { LogsBucket } from "../api";
import { Tooltip, TooltipProvider } from "../components/ui/tooltip";
import { formatTimeSec } from "../i18n/datetime";

const ERROR_COLOR = "var(--danger-strong)";
const OTHER_COLOR = "var(--chart-1)";

// LogsHistogram draws log volume per time bucket, error/fatal stacked in red
// over everything else in blue. With onPick each bar is a button that hands
// back its bucket start, so the page can narrow its window to it.
export default function LogsHistogram({ buckets, onPick }: { buckets: LogsBucket[]; onPick?: (startMS: number) => void }) {
  const { t } = useTranslation("logs");
  if (!buckets.length) return null;
  const oldestFirst = [...buckets].sort((a, b) => a.start_ms - b.start_ms);
  // Lines without a parsed level (old agents predate classification) count
  // toward the blue volume: they are real traffic, just unstamped.
  const levelTotal = (b: LogsBucket, keys: string[]) => keys.reduce((sum, k) => sum + (b.counts[k] ?? 0), 0);
  const totals = oldestFirst.map((b) => {
    const known = levelTotal(b, ["info", "warn", "debug", "error", "fatal"]);
    const unknown = Object.entries(b.counts).reduce((sum, [k, n]) => (["info", "warn", "debug", "error", "fatal"].includes(k) ? sum : sum + n), 0);
    return known + unknown;
  });
  const max = Math.max(...totals, 1);
  return (
    <div className="rounded-lg border border-border bg-surface-floating px-3 py-2.5" data-testid="logs-histogram">
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1">
        <span className="text-label text-fg-subtle">
          {t("histogram.caption")}
        </span>
        <ul data-part="legend" className="m-0 flex list-none items-center gap-3 p-0 text-label text-fg-muted">
          {([["error", ERROR_COLOR], ["other", OTHER_COLOR]] as const).map(([key, color]) => (
            <li key={key} className="flex items-center gap-1">
              <span aria-hidden="true" className="h-2.5 w-2.5 rounded-xs" style={{ background: color }} />
              {t(`histogram.legend.${key}`)}
            </li>
          ))}
        </ul>
      </div>
      <TooltipProvider>
        <div className="mt-2 flex h-16 items-end gap-0.5">
          {oldestFirst.map((b, i) => {
            const bad = (b.counts["error"] ?? 0) + (b.counts["fatal"] ?? 0); // unstamped lines are not "bad"
            const good = totals[i] - bad;
            return (
              <Tooltip key={b.start_ms} content={`${formatTimeSec(b.start_ms)} · ${totals[i]}`}>
                <div
                  role={onPick ? "button" : "img"}
                  tabIndex={onPick ? 0 : undefined}
                  aria-label={`${formatTimeSec(b.start_ms)} ${totals[i]}`}
                  onClick={() => onPick?.(b.start_ms)}
                  onKeyDown={(e) => {
                    if (onPick && (e.key === "Enter" || e.key === " ")) {
                      e.preventDefault();
                      onPick(b.start_ms);
                    }
                  }}
                  className={onPick ? "flex min-w-[3px] flex-1 cursor-pointer flex-col justify-end" : "flex min-w-[3px] flex-1 cursor-default flex-col justify-end"}
                  style={{ height: `${Math.max((totals[i] / max) * 100, 3)}%` }}
                >
                  <div className="rounded-xs" style={{ background: ERROR_COLOR, height: totals[i] ? `${(bad / totals[i]) * 100}%` : 0 }} />
                  <div className="rounded-xs" style={{ background: OTHER_COLOR, height: totals[i] ? `${(good / totals[i]) * 100}%` : 0 }} />
                </div>
              </Tooltip>
            );
          })}
        </div>
      </TooltipProvider>
    </div>
  );
}
