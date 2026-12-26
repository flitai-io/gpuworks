import { useId, type ReactNode } from "react";
import { DetailList, DetailListItem, DetailListLabel, DetailListValue } from "../components/ui/detail-list";
import { cn } from "../lib/utils";

export type Fact = { key: string; label: ReactNode; value: ReactNode;
  /** Takes a whole row, for a path or a command. */
  wide?: boolean };

// How many facts share a row follows the room the list has, not the window:
// the same list is read on a page and in a drawer.
const PAIR = "[grid-template-columns:repeat(var(--facts),fit-content(calc(45%/var(--facts)))_minmax(0,1fr))]";
const COLUMNS = {
  1: "[--facts:1]",
  2: "[--facts:1] @[560px]:[--facts:2]",
  3: "[--facts:1] @[560px]:[--facts:2] @[880px]:[--facts:3]",
  4: "[--facts:1] @[560px]:[--facts:2] @[1120px]:[--facts:4]",
} as const;

/**
 * Facts lists what is known about one thing, a name and its value each. The
 * names line up, and a value starts beside its name and wraps, so a long path
 * or command stays readable. A frame sets a list apart on a page; inside a
 * card, a notice or a dialog that already has one it is left out.
 */
export function Facts({ items, title, action, columns = 1, framed = true, className }: {
  items: readonly Fact[]; title?: ReactNode; action?: ReactNode;
  /** The most facts on one row, where there is room. */
  columns?: keyof typeof COLUMNS;
  framed?: boolean; className?: string;
}) {
  const id = useId();
  return <div className={cn("@container min-w-0", className)}>
    {(title != null || action != null) && <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
      {title != null && <span id={id} className="text-body font-semibold text-fg-default">{title}</span>}{action}
    </div>}
    <DetailList aria-labelledby={title != null ? id : undefined}
      className={cn("grid gap-0 p-0", COLUMNS[columns], PAIR, framed ? "rounded-sm border border-border" : "gap-x-3 gap-y-1.5 overflow-visible rounded-none border-0 bg-transparent")}>
      {items.map(({ key, label, value, wide }) => <DetailListItem key={key}
        className={cn("grid min-h-0 grid-cols-subgrid items-stretch gap-0 py-0", wide ? "col-span-full" : "col-span-2", framed ? "outline outline-border-subtle" : "gap-x-3")}>
        <DetailListLabel className={cn("font-normal [overflow-wrap:anywhere]", framed ? "bg-surface-raised px-3 py-2 text-fg-muted" : "text-fg-subtle")}>{label}</DetailListLabel>
        <DetailListValue className={cn("ml-0 max-w-none text-left text-fg-default [overflow-wrap:anywhere]", wide && "-col-end-1 col-start-2", framed && "border-l border-border-subtle px-3 py-2")}>{value}</DetailListValue>
      </DetailListItem>)}
    </DetailList>
  </div>;
}
