import { useState, type CSSProperties, type ReactNode } from "react";
import { getExpandedRowModel, type ColumnDef, type SortingState } from "@tanstack/react-table";
import { useTranslation } from "react-i18next";
import { DataTableColumnHeader, useDataTable } from "../../components/ui/data-table";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../components/ui/table";
import { FramedTable, RowExpandButton } from "../../ui-kit/FramedTable";
import { Pager } from "../../ui-kit/Pager";

const PAGE_ROWS = 50;

export interface StatsColumn<T> {
  key: string;
  title: string;
  width?: number;
  /** Orders two rows ascending; a column without it cannot be sorted. */
  compare?: (a: T, b: T) => number;
  render: (row: T) => ReactNode;
}

/**
 * StatsTable is the detail table of an analytics tab: every row is already in
 * the page, sorted here, with its rows a level down behind an expand button
 * and a totals line under all of them. ResourceTable has neither of the two.
 */
export default function StatsTable<T>({ label, columns, rows, rowKey, childrenOf, sortBy, minWidth, totals, rowStyle }: {
  /** Names the table for assistive technology. */
  label: string;
  columns: StatsColumn<T>[];
  rows: T[];
  rowKey: (row: T) => string;
  childrenOf?: (row: T) => T[] | undefined;
  /** The column the table starts ordered by, largest first. */
  sortBy: string;
  minWidth: number;
  /** One cell per column. */
  totals?: ReactNode[];
  rowStyle?: (row: T) => CSSProperties | undefined;
}) {
  const { t } = useTranslation("analytics");
  const { t: tCommon } = useTranslation("common");
  const [sorting, setSorting] = useState<SortingState>([{ id: sortBy, desc: true }]);
  const [page, setPage] = useState(1);
  const current = Math.min(page, Math.max(1, Math.ceil(rows.length / PAGE_ROWS)));
  const { table } = useDataTable<T>({
    data: rows,
    columns: columns.map((column): ColumnDef<T> => ({
      id: column.key,
      accessorFn: (row) => row,
      enableSorting: Boolean(column.compare),
      enableHiding: false,
      sortingFn: (a, b) => column.compare?.(a.original, b.original) ?? 0,
    })),
    getRowId: rowKey,
    getSubRows: childrenOf,
    getExpandedRowModel: getExpandedRowModel(),
    paginateExpandedRows: false,
    autoResetPageIndex: false,
    autoResetExpanded: false,
    enableMultiSort: false,
    state: { sorting, pagination: { pageIndex: current - 1, pageSize: PAGE_ROWS } },
    onSortingChange: (next) => { setSorting(next); setPage(1); },
  });
  const shown = table.getRowModel().rows;
  const labels = { ascending: tCommon("resourceTable.sortAscending"), descending: tCommon("resourceTable.sortDescending"), resetSorting: tCommon("resourceTable.sortReset") };
  return (
    <>
      <FramedTable aria-label={label} style={{ minWidth }} containerClassName="rounded-none border-0">
        <TableHeader>
          <TableRow>
            {columns.map((column) => {
              const control = table.getColumn(column.key)!;
              const sorted = control.getIsSorted();
              return (
                <TableHead key={column.key} style={{ width: column.width }} className="whitespace-nowrap" aria-sort={sorted === "asc" ? "ascending" : sorted === "desc" ? "descending" : undefined}>
                  <DataTableColumnHeader column={control} label={column.title} labels={labels} />
                </TableHead>
              );
            })}
          </TableRow>
        </TableHeader>
        <TableBody>
          {shown.length === 0 && <TableRow><TableCell colSpan={columns.length} className="py-8 text-center">{t("state.noRows")}</TableCell></TableRow>}
          {shown.map((row, index) => {
            const expanded = row.getIsExpanded();
            return (
              <TableRow key={row.id} index={index} data-row-key={row.id} data-child-row={row.depth > 0 || undefined} style={rowStyle?.(row.original)}>
                {columns.map((column, i) => (
                  <TableCell key={column.key}>
                    {i === 0 && childrenOf ? (
                      <div className="flex items-start gap-1" style={{ paddingInlineStart: row.depth * 24 }}>
                        {row.getCanExpand()
                          ? <RowExpandButton expanded={expanded} onToggle={row.getToggleExpandedHandler()}
                              label={tCommon(expanded ? "resourceTable.collapseRow" : "resourceTable.expandRow")} />
                          : <span aria-hidden="true" className="w-6 shrink-0" />}
                        <div className="min-w-0">{column.render(row.original)}</div>
                      </div>
                    ) : column.render(row.original)}
                  </TableCell>
                ))}
              </TableRow>
            );
          })}
        </TableBody>
        {totals && (
          <tfoot>
            <TableRow className="border-t border-b-0">
              {columns.map((column, i) => <TableCell key={column.key} className={i === 0 ? "font-semibold" : undefined}>{totals[i]}</TableCell>)}
            </TableRow>
          </tfoot>
        )}
      </FramedTable>
      {rows.length > PAGE_ROWS && <Pager className="px-3" page={current} pageSize={PAGE_ROWS} total={rows.length} onChange={setPage} />}
    </>
  );
}
