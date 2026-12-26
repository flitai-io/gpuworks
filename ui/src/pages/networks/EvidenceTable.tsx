import type { ReactNode } from "react";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../components/ui/table";
import { FramedTable } from "../../ui-kit/FramedTable";

export interface EvidenceColumn<T> {
  key: string;
  title: ReactNode;
  render: (row: T) => ReactNode;
  /** Long text wraps here; every other cell stays on one line and the table scrolls sideways. */
  wrap?: boolean;
}

// An opaque pinned cell would paint over the row's rule without the clip.
const PINNED = "sticky left-0 z-1 bg-surface-floating bg-clip-padding";

/**
 * EvidenceTable lists all of one test's measurements: the ports of a pair, or
 * a grid with a column per node or card, whose first column stays in view.
 */
export default function EvidenceTable<T>({ columns, rows, rowKey, pinFirst = false }: {
  columns: EvidenceColumn<T>[]; rows: T[]; rowKey: (row: T) => string; pinFirst?: boolean;
}) {
  const pinned = (index: number) => (pinFirst && index === 0 ? PINNED : "");
  return (
    <FramedTable>
      <TableHeader>
        <TableRow>{columns.map((c, i) => <TableHead key={c.key} className={`whitespace-nowrap ${pinned(i)}`}>{c.title}</TableHead>)}</TableRow>
      </TableHeader>
      <TableBody>
        {rows.map((row) => (
          <TableRow key={rowKey(row)}>{columns.map((c, i) => <TableCell key={c.key} className={`${c.wrap ? "min-w-60 whitespace-normal" : "whitespace-nowrap"} ${pinned(i)}`}>{c.render(row)}</TableCell>)}</TableRow>
        ))}
      </TableBody>
    </FramedTable>
  );
}

/** A port or card by name with its address. */
export function PortAddress({ name, ip }: { name?: string; ip?: string }) {
  if (!name) return "—";
  return <span className="inline-flex items-center gap-1.5 whitespace-nowrap"><code className="font-mono">{name}</code><span className="text-fg-muted">{ip || "—"}</span></span>;
}

/** The evidence behind one pair opens this wide where the window allows. */
export const PAIR_DIALOG_STYLE = { width: "min(860px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" };
