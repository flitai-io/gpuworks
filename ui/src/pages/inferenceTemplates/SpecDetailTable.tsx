import type { ReactNode } from "react";
import { TableBody, TableCell, TableHead, TableRow } from "../../components/ui/table";
import { FramedTable } from "../../ui-kit/FramedTable";

export function SpecDetailTable({ label, children }: { label: string; children: ReactNode }) {
  return <FramedTable aria-label={label}>
    <TableBody>{children}</TableBody>
  </FramedTable>;
}

export function SpecDetailRow({ label, children }: { label: string; children: ReactNode }) {
  return <TableRow>
    <TableHead scope="row" className="w-24 border-r border-border-subtle px-4 py-2! align-middle font-normal text-fg-muted">{label}</TableHead>
    <TableCell className="px-4 align-middle [overflow-wrap:anywhere]">{children}</TableCell>
  </TableRow>;
}
