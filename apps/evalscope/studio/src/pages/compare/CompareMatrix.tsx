import { Table, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { useTranslation } from "react-i18next";
import type { CompareCell, CompareResponse } from "../../api/types";
import { formatScore } from "../../utils/format";

type Row = {
  key: string;
  kind: "benchmark" | "subset" | "mean";
  label: string;
  metric?: string;
  lowerBetter?: boolean;
  displayKind: string;
  cells: Map<string, { score: number | null; best: boolean }>;
  benchmarks?: Map<string, number>;
  children?: Row[];
};

const cellMap = (cells: CompareCell[]) =>
  new Map(cells.map((c) => [c.task_id, { score: c.score, best: !!c.best }] as const));

export function buildRows(data: CompareResponse, meanLabel: string): Row[] {
  const rows: Row[] = data.rows.map((r) => ({
    key: r.ref,
    kind: "benchmark",
    label: r.pretty_name,
    metric: r.metric,
    lowerBetter: r.direction === "lower_is_better",
    displayKind: r.display_kind,
    cells: cellMap(r.cells),
    children: r.subsets.length
      ? r.subsets.map((s) => ({
          key: `${r.ref}::${s.name}`,
          kind: "subset" as const,
          label: s.name,
          displayKind: r.display_kind,
          cells: cellMap(s.cells),
        }))
      : undefined,
  }));
  if (data.summary.length)
    rows.push({
      key: "__mean__",
      kind: "mean",
      label: meanLabel,
      displayKind: "percent",
      cells: new Map(data.summary.map((s) => [s.task_id, { score: s.mean_primary, best: false }] as const)),
      benchmarks: new Map(data.summary.map((s) => [s.task_id, s.benchmarks] as const)),
    });
  return rows;
}

/** Rows where every compared task has a score. */
export const commonRows = (data: CompareResponse) =>
  data.rows.filter((r) => data.tasks.every((tk) => r.cells.find((c) => c.task_id === tk.task_id)?.score != null));

export function CompareMatrix({ data }: { data: CompareResponse }) {
  const { t } = useTranslation();
  const rows = buildRows(data, t("compare:matrix.mean"));

  const columns: ColumnsType<Row> = [
    {
      title: t("compare:matrix.benchmark"),
      dataIndex: "label",
      render: (label: string, r) => (
        <span style={{ fontWeight: r.kind === "mean" ? 600 : undefined }}>
          {label}
          {r.metric ? (
            <Typography.Text type="secondary" style={{ marginInlineStart: 6, fontSize: 12 }}>
              {r.metric}
              {r.lowerBetter ? ` · ${t("compare:matrix.lowerBetter")}` : ""}
            </Typography.Text>
          ) : null}
        </span>
      ),
    },
    ...data.tasks.map((tk) => ({
      key: tk.task_id,
      align: "right" as const,
      title: (
        <div style={{ lineHeight: 1.3 }}>
          <div>{tk.name}</div>
          <Typography.Text type="secondary" style={{ fontSize: 12, fontWeight: 400 }}>
            {tk.model_label}
          </Typography.Text>
        </div>
      ),
      render: (_: unknown, r: Row) => {
        const c = r.cells.get(tk.task_id);
        if (!c || c.score == null) return <Typography.Text type="secondary">—</Typography.Text>;
        const text = formatScore(c.score, null, r.displayKind);
        return (
          <span
            style={{ fontVariantNumeric: "tabular-nums", fontWeight: c.best || r.kind === "mean" ? 600 : undefined }}
          >
            {text}
            {c.best ? (
              <span role="img" aria-label={t("compare:matrix.best")} style={{ marginInlineStart: 4 }}>
                ★
              </span>
            ) : null}
            {r.kind === "mean" ? (
              <Typography.Text type="secondary" style={{ marginInlineStart: 6, fontSize: 12, fontWeight: 400 }}>
                {t("compare:matrix.meanOf", { count: r.benchmarks?.get(tk.task_id) ?? 0 })}
              </Typography.Text>
            ) : null}
          </span>
        );
      },
    })),
  ];

  return (
    <Table<Row>
      rowKey="key"
      size="middle"
      columns={columns}
      dataSource={rows}
      pagination={false}
      scroll={{ x: "max-content" }}
      expandable={{ indentSize: 16 }}
    />
  );
}
