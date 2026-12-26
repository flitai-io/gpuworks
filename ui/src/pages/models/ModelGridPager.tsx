import { getCoreRowModel, useReactTable } from "@tanstack/react-table";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { DataTablePagination } from "../../components/ui/data-table";
import { PAGE_SIZE_OPTIONS } from "../../components/resourceTable/columnPrefs";

const NONE: never[] = [];

/** The card view's pager: the list view's footer (ResourceTable), without its table. */
export default function ModelGridPager({ current, pageSize, total, onChange }: {
  /** One-based, as the list API counts it. */
  current: number;
  pageSize: number;
  total: number;
  onChange: (page: number, pageSize: number) => void;
}) {
  const { t } = useTranslation("common");
  const page = { pageIndex: current - 1, pageSize };
  const table = useReactTable({
    data: NONE, columns: NONE, getCoreRowModel: getCoreRowModel(), manualPagination: true, rowCount: total, state: { pagination: page },
    onPaginationChange: (updater) => {
      const next = typeof updater === "function" ? updater(page) : updater;
      onChange(next.pageSize === pageSize ? next.pageIndex + 1 : 1, next.pageSize);
    },
  });
  const count = table.getPageCount();
  // Short lists expose all seven pages. Longer lists keep two neighbours on either side.
  const visible = count <= 7 ? count : 5;
  const start = Math.max(1, Math.min(current - 2, count - visible + 1));
  return <div className="model-grid-pager resource-table-footer flex flex-wrap items-center justify-between gap-4 pt-4">
    <span className="shrink-0 whitespace-nowrap text-label tabular-nums text-fg-muted">{t("resourceTable.total", { count: total })}</span>
    {count > 1 && <div className="flex gap-1">
      {Array.from({ length: visible }, (_, index) => start + index).map((number) =>
        <Button key={number} size="sm" variant={current === number ? "primary" : "tertiary"} aria-current={current === number ? "page" : undefined}
          onClick={() => table.setPageIndex(number - 1)}>{number}</Button>)}
    </div>}
    <DataTablePagination className="w-auto min-w-0 flex-1 px-0 py-0" table={table} pageSizeOptions={PAGE_SIZE_OPTIONS} labels={{
      firstPage: t("resourceTable.firstPage"), lastPage: t("resourceTable.lastPage"), nextPage: t("resourceTable.nextPage"), previousPage: t("resourceTable.previousPage"), rowsPerPage: t("resourceTable.rowsPerPage"),
      pageSummary: (at, count) => t("resourceTable.pageSummary", { current: at, count }),
    }} />
  </div>;
}
