import { Card, Select, Space, Switch, Table, Tag, Typography } from "antd";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { listBenchmarkRows } from "../../api/endpoints/custom";
import { qk } from "../../api/hooks/queries";
import type { BenchmarkRow } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { truncate } from "../../utils/format";

/** Paged view of the materialized rows (api.md §9.2 `GET /benchmarks/{name}/rows`). */
export function BenchmarkRows({ name, subsets, revision }: { name: string; subsets: string[]; revision: number }) {
  const { t } = useTranslation();
  const [subset, setSubset] = useState<string | undefined>(undefined);
  const [errorsOnly, setErrorsOnly] = useState(false);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);
  const q = { subset, page, page_size: pageSize, errors_only: errorsOnly };
  const rows = useQuery({
    queryKey: [...qk.benchmarkRows(name, q), revision],
    queryFn: () => listBenchmarkRows(name, q),
    placeholderData: keepPreviousData,
    retry: false,
  });

  return (
    <Card
      size="small"
      title={t("benchmark:rows.title")}
      extra={
        <Space wrap>
          <Select
            allowClear
            aria-label={t("benchmark:rows.subset")}
            placeholder={t("benchmark:rows.allSubsets")}
            style={{ minWidth: 140 }}
            value={subset}
            options={subsets.map((s) => ({ value: s, label: s }))}
            onChange={(v: string | undefined) => {
              setSubset(v);
              setPage(1);
            }}
          />
          <Space size={6}>
            <Switch
              checked={errorsOnly}
              aria-label={t("benchmark:rows.errorsOnly")}
              onChange={(v) => {
                setErrorsOnly(v);
                setPage(1);
              }}
            />
            <Typography.Text>{t("benchmark:rows.errorsOnly")}</Typography.Text>
          </Space>
        </Space>
      }
    >
      {rows.error ? <ErrorAlert error={rows.error} onRetry={() => void rows.refetch()} compact /> : null}
      <Table<BenchmarkRow>
        size="small"
        rowKey={(r) => `${r.file}:${r.line}`}
        loading={rows.isFetching}
        scroll={{ x: "max-content" }}
        dataSource={rows.data?.items ?? []}
        locale={{ emptyText: t("benchmark:rows.empty") }}
        rowClassName={(r) => (r.error ? "studio-row-wrong" : "")}
        pagination={{
          current: page,
          pageSize,
          total: rows.data?.total ?? 0,
          showSizeChanger: true,
          pageSizeOptions: [10, 20, 50],
          showTotal: (total) => t("common:pagination.total", { total }),
          onChange: (p, s) => {
            setPage(p);
            setPageSize(s);
          },
        }}
        columns={[
          { title: t("benchmark:rows.line"), dataIndex: "line", width: 70 },
          { title: t("benchmark:rows.file"), dataIndex: "file" },
          {
            title: t("benchmark:rows.subsetCol"),
            render: (_: unknown, r) => (r.record ? <Tag>{r.record.subset}</Tag> : "—"),
          },
          { title: "ID", render: (_: unknown, r) => r.record?.id ?? "—" },
          { title: t("benchmark:rows.input"), render: (_: unknown, r) => truncate(r.record?.input ?? "", 80) },
          {
            title: t("benchmark:rows.target"),
            render: (_: unknown, r) => {
              const v = r.record?.target;
              return v == null ? "—" : truncate(Array.isArray(v) ? v.join(", ") : v, 40);
            },
          },
          {
            title: t("benchmark:rows.error"),
            dataIndex: "error",
            render: (v: string | null) => (v ? <Typography.Text type="danger">{v}</Typography.Text> : "—"),
          },
        ]}
      />
    </Card>
  );
}
