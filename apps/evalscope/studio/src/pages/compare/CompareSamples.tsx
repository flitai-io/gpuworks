import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Alert, Select, Space, Table, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { getCompareSamples } from "../../api/endpoints/tasks";
import { qk } from "../../api/hooks/queries";
import type { CompareResponse, CompareSamplesResponse } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { EmptyState } from "../../components/misc";
import { taskLabels } from "./CompareChart";
import { scoreNumber } from "../../utils/format";

export const SAMPLES_MIN_TASKS = 2;
export const SAMPLES_MAX_TASKS = 4;
const PAGE_SIZE = 20;

type Diff = "all" | "disagree" | "all_wrong" | "all_right";
const DIFFS: Diff[] = ["all", "disagree", "all_wrong", "all_right"];
type SampleRow = CompareSamplesResponse["items"][number];

function Verdict({ value: raw }: { value: unknown }) {
  const { t } = useTranslation();
  const value = scoreNumber(raw);
  if (value == null) return <Typography.Text type="secondary">—</Typography.Text>;
  if (value >= 1)
    return (
      <span role="img" aria-label={t("compare:samples.right")} style={{ color: "var(--ant-color-success, #3ab333)" }}>
        ✓
      </span>
    );
  if (value <= 0)
    return (
      <span role="img" aria-label={t("compare:samples.wrong")} style={{ color: "var(--ant-color-error, #db2e43)" }}>
        ✗
      </span>
    );
  return <Typography.Text type="secondary">{value.toFixed(2)}</Typography.Text>;
}

export function CompareSamples({
  ids,
  data,
  benchmark,
  onBenchmark,
}: {
  ids: string[];
  data: CompareResponse;
  benchmark: string | null;
  onBenchmark: (ref: string) => void;
}) {
  const { t } = useTranslation();
  const [diff, setDiff] = useState<Diff>("all");
  const [page, setPage] = useState(1);
  const supported = ids.length >= SAMPLES_MIN_TASKS && ids.length <= SAMPLES_MAX_TASKS;
  const ref = data.rows.find((r) => r.ref === benchmark)?.ref ?? data.rows[0]?.ref ?? "";
  const idsKey = ids.join(",");

  useEffect(() => setPage(1), [idsKey, ref, diff]);

  const query = useQuery({
    queryKey: qk.compareSamples({ ids: idsKey, benchmark: ref, diff, page }),
    queryFn: () => getCompareSamples({ tasks: ids, benchmark: ref, diff, page, page_size: PAGE_SIZE }),
    enabled: supported && !!ref,
    placeholderData: keepPreviousData,
    retry: false,
  });

  if (!supported) return <Alert type="info" showIcon message={t("compare:samples.needsTwoToFour")} />;
  if (!ref) return <EmptyState title={t("compare:samples.noBenchmark")} />;

  const labels = taskLabels(data.tasks);
  const columns: ColumnsType<SampleRow> = [
    { title: "#", dataIndex: "index", width: 64 },
    {
      title: t("compare:samples.input"),
      dataIndex: "input_preview",
      render: (v: string) => <div style={{ minWidth: 220, maxWidth: 360, wordBreak: "break-word" }}>{v}</div>,
    },
    {
      title: t("compare:samples.reference"),
      dataIndex: "reference",
      render: (v: SampleRow["reference"]) => (
        <Typography.Text code>{Array.isArray(v) ? v.join(" | ") : (v ?? "—")}</Typography.Text>
      ),
    },
    ...data.tasks.map((tk, i) => ({
      key: tk.task_id,
      title: labels[i],
      render: (_: unknown, row: SampleRow) => {
        const c = row.cells.find((x) => x.task_id === tk.task_id);
        if (!c) return "—";
        return (
          <Space size={6}>
            <Typography.Text code>{c.extracted ?? "—"}</Typography.Text>
            <Verdict value={c.main_value} />
          </Space>
        );
      },
    })),
  ];

  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      <Space wrap>
        <Select
          aria-label={t("compare:samples.benchmark")}
          value={ref}
          onChange={onBenchmark}
          style={{ minWidth: 200 }}
          options={data.rows.map((r) => ({ value: r.ref, label: r.pretty_name }))}
        />
        <Select<Diff>
          aria-label={t("compare:samples.diff")}
          value={diff}
          onChange={setDiff}
          style={{ minWidth: 160 }}
          options={DIFFS.map((d) => ({ value: d, label: t(`compare:samples.diffOption.${d}`) }))}
        />
      </Space>
      {query.isError ? <ErrorAlert error={query.error} onRetry={() => void query.refetch()} /> : null}
      <Table<SampleRow>
        rowKey="index"
        size="middle"
        columns={columns}
        dataSource={query.data?.items ?? []}
        loading={query.isFetching}
        scroll={{ x: "max-content" }}
        locale={{ emptyText: t("compare:samples.empty") }}
        pagination={{
          current: page,
          pageSize: PAGE_SIZE,
          total: query.data?.total ?? 0,
          showSizeChanger: false,
          showTotal: (total) => t("common:pagination.total", { total }),
          onChange: setPage,
        }}
      />
    </Space>
  );
}
