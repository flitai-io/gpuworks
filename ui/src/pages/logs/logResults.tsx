import { logColors } from "../../theme/terminalTheme";
import type { LogEntry } from "../../api";

// A traceback head starts a Python exception dump; frame lines indent with
// whitespace and usually quote a file. Anything else (a different instance,
// a non-indented line) ends the block.
const TRACEBACK_HEAD = /Traceback \(most recent call last\):/;
const FRAME_LINE = /^\s+(File |Corruption |^\s)|^\s+\.{3}\^+$/;

export interface TracebackBlock {
  head: LogEntry;
  frames: LogEntry[];
}

export function isTracebackHead(line: string): boolean {
  return TRACEBACK_HEAD.test(line);
}

export function isTracebackFrame(line: string): boolean {
  return FRAME_LINE.test(line.trimEnd()) || /^\s{2,}/.test(line);
}

// foldTracebacks groups per-instance traceback dumps so a 60-line exception
// reads as one row instead of drowning the stream. Search results arrive
// newest-first, which puts a traceback's frames ABOVE its head row in display
// order; folding therefore runs over the chronological view (the reversed
// input) and hands the rows back in display order, with block.frames kept
// chronological so an expanded block reads like the engine printed it. A head
// whose frames fall outside the loaded page yields an empty block and the row
// renders unfolded. Rows outside blocks pass through untouched.
export function foldTracebacks(entries: LogEntry[]): Array<{ entry: LogEntry; block?: TracebackBlock }> {
  const folded: Array<{ entry: LogEntry; block?: TracebackBlock }> = [];
  let block: TracebackBlock | undefined;
  let instance = "";
  for (const e of [...entries].reverse()) {
    if (block && e.instance === instance && isTracebackFrame(e.line)) {
      block.frames.push(e);
      continue;
    }
    block = undefined;
    if (isTracebackHead(e.line)) {
      block = { head: e, frames: [] };
      instance = e.instance;
      folded.push({ entry: e, block });
      continue;
    }
    folded.push({ entry: e });
  }
  return folded.reverse();
}

// buildQuery combines the free-form query and the selected chips. Chips OR
// among themselves (one click covers several signatures) and AND with the
// free-form text; multi-word chips are quoted for FTS5.
export function buildQuery(q: string, chips: string[]): string {
  const chipPart = chips
    .map((c) => (/\s/.test(c) ? `"${c}"` : c))
    .join(" OR ");
  const text = q.trim();
  const signatures = chips.length > 1 ? `(${chipPart})` : chipPart;
  // FTS5 has no implicit AND beside parentheses; group text to preserve its ORs.
  if (!text) return signatures;
  return signatures ? `(${text}) AND ${signatures}` : text;
}

// highlightTokens extracts the literal terms a result line should emphasize:
// quotes, grouping and FTS5 operators are structural, not content.
export function highlightTokens(query: string): string[] {
  return query
    .replace(/\(|\)|"/g, " ")
    .split(/\s+/)
    .filter((t) => t && t.toUpperCase() !== "OR" && t.toUpperCase() !== "AND" && t.toUpperCase() !== "NOT");
}

export function HighlightedLine({ line, tokens }: { line: string; tokens: string[] }) {
  if (!tokens.length) return <>{line}</>;
  const escaped = tokens.map((t) => t.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"));
  const re = new RegExp(`(${escaped.join("|")})`, "gi");
  const parts = line.split(re);
  return (
    <>
      {parts.map((part, i) =>
        re.test(part) && escaped.some((e) => new RegExp(`^${e}$`, "i").test(part)) ? (
          <mark key={i} className="rounded-xs bg-warning-surface-raised px-px text-fg-default">
            {part}
          </mark>
        ) : (
          <span key={i}>{part}</span>
        ),
      )}
    </>
  );
}

const LEVEL_COLORS: Record<string, string> = {
  error: logColors.error,
  fatal: logColors.error,
  warn: logColors.warning,
  debug: logColors.muted,
};

export function levelColor(level?: string): string | undefined {
  return level ? LEVEL_COLORS[level] : undefined;
}

// toCsv renders the current result set for offline analysis.
export function toCsv(entries: LogEntry[]): string {
  const esc = (v: string | number) => {
    const s = String(v);
    return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
  };
  const head = "TimeMS,Level,Source,Instance,Node,Line";
  const rows = entries.map((e) => [e.time_ms, e.level, e.source, e.instance, e.node, e.line].map(esc).join(","));
  return [head, ...rows].join("\n");
}
