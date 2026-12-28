import { forwardRef, type MouseEvent, type ComponentPropsWithoutRef } from "react";
import { Button } from "../components/ui/button";
import { ConsoleIcon } from "./consoleIcons";
import { Table } from "../components/ui/table";
import { cn } from "../lib/utils";

/**
 * FramedTable is the one look of the console's tables, that of Zeron's
 * DataTable: a frame whose header sits on the table's own surface at medium
 * weight. Zeron's variant="bordered" paints a grey, bolder header, so no page
 * uses it. ResourceTable is built on it; a page takes it directly only for a
 * table ResourceTable cannot draw (grouped rows, a fixed set of facts).
 */
export const FramedTable = forwardRef<HTMLTableElement, Omit<ComponentPropsWithoutRef<typeof Table>, "variant">>(
  function FramedTable({ className, containerClassName, ...props }, ref) {
    return <Table ref={ref} {...props} className={cn("[&>tbody>tr>td]:text-fg-default", className)}
      containerClassName={cn("max-w-full overflow-x-auto rounded-xl border border-border bg-surface-floating", containerClassName)} />;
  },
);

export function RowExpandButton({ expanded, label, onToggle, controls }: {
  expanded: boolean; label: string; controls?: string; onToggle: (event: MouseEvent<HTMLButtonElement>) => void;
}) {
  const Chevron = expanded ? ConsoleIcon.chevronDown : ConsoleIcon.chevronRight;
  return <Button type="button" size="xs" variant="ghost" iconOnly aria-label={label}
    aria-expanded={expanded} aria-controls={controls} onClick={event => { event.stopPropagation(); onToggle(event); }}>
    <Chevron size={16} aria-hidden="true" />
  </Button>;
}
