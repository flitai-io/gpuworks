import type { ReactNode } from "react";
import { HelpTip } from "../../ui-kit/HelpTip";

export interface StatItem {
  key: string;
  title: string;
  value: string;
  /** The exact figure, shown as the value's title when value is abbreviated. */
  exact?: string;
  sub?: ReactNode;
  /** A swatch matching the series this figure is in the chart. */
  dot?: string;
  /** What the figure means, behind an info icon. */
  tip?: string;
}

// StatCards is the row of summary figures above a tab's chart.
export default function StatCards({ items }: { items: StatItem[] }) {
  return (
    <div className="mb-4 grid grid-cols-[repeat(auto-fit,minmax(170px,1fr))] gap-3">
      {items.map((item) => (
        <div key={item.key} data-stat={item.key} className="rounded-xl border border-border bg-surface-floating p-3">
          <div className="flex items-center gap-1.5 whitespace-nowrap">
            {item.dot && <span aria-hidden="true" className="inline-block size-2 rounded-xs" style={{ background: item.dot }} />}
            <span className="text-fg-muted">{item.title}</span>
            {item.tip && <HelpTip content={item.tip} label={item.tip} />}
          </div>
          <div title={item.exact} className="text-2xl leading-snug font-semibold whitespace-nowrap text-fg-default tabular-nums">{item.value}</div>
          {item.sub != null && <span className="text-label text-fg-muted">{item.sub}</span>}
        </div>
      ))}
    </div>
  );
}
