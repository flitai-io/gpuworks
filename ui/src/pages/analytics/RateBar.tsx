import { colors } from "../../theme/tokens";
import { DASH, fmtPct } from "./format";

// RateBar is a percentage with a small bar; null is a dash.
export default function RateBar({ percent, color = colors.chartPrimary }: { percent: number | null; color?: string }) {
  if (percent == null) return <span className="text-fg-muted">{DASH}</span>;
  return (
    <span className="inline-flex items-center gap-2">
      <span aria-hidden="true" className="h-1.5 w-14 flex-none overflow-hidden rounded-full bg-emphasis">
        <span className="block h-full rounded-full" style={{ width: `${Math.min(100, Math.max(0, percent))}%`, background: color }} />
      </span>
      <span>{fmtPct(percent)}</span>
    </span>
  );
}
