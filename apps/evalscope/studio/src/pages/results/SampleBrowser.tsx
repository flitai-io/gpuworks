import { CheckOutlined, CloseOutlined, DownloadOutlined } from "@ant-design/icons";
import { Alert, Button, Checkbox, Dropdown, Input, Select, Space, Table, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";
import { StudioApiError } from "../../api/client";
import { taskExportUrl } from "../../api/endpoints/tasks";
import { useSamples } from "../../api/hooks/queries";
import type { BenchmarkResult, SampleItem, SamplesQuery } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { EmptyState, PageSkeleton } from "../../components/misc";
import { StructuredSummaryPanel } from "../../components/structured/StructuredSummaryPanel";
import { scoreNumber, truncate } from "../../utils/format";
import { SampleDetail } from "./SampleDetail";

const STATUSES = ["success", "degraded", "excluded"] as const;

export function SampleBrowser({ taskId, benchmarks }: { taskId: string; benchmarks: BenchmarkResult[] }) {
  const { t } = useTranslation();
  const [sp, setSp] = useSearchParams();
  const scored = benchmarks.filter((b) => b.primary);
  const benchmark = sp.get("benchmark") || scored[0]?.ref || "";
  const [q, setQ] = useState(sp.get("q") ?? "");
  const query: SamplesQuery = {
    benchmark,
    subset: sp.get("subset") || undefined,
    only_wrong: sp.get("only_wrong") === "1" || undefined,
    status: (sp.get("status") as SamplesQuery["status"]) || undefined,
    q: sp.get("q") || undefined,
    error_category: sp.get("error_category") || undefined,
    page: Number(sp.get("page") ?? 1),
    page_size: 20,
  };
  const samples = useSamples(taskId, query, !!benchmark);

  const update = (patch: Record<string, string | undefined>) => {
    const next = new URLSearchParams(sp);
    for (const [k, v] of Object.entries(patch)) {
      if (v) next.set(k, v);
      else next.delete(k);
    }
    if (!("page" in patch)) next.delete("page");
    setSp(next, { replace: true });
  };

  if (!scored.length) return null;

  const columns: ColumnsType<SampleItem> = [
    {
      title: "#",
      key: "index",
      width: 56,
      // The index counts within a subset: name the subset when several are listed together.
      render: (_: unknown, r: SampleItem) =>
        !query.subset && (samples.data?.subsets.length ?? 0) > 1 ? (
          <span style={{ whiteSpace: "nowrap" }}>
            <Typography.Text type="secondary">{r.subset}</Typography.Text> {r.index}
          </span>
        ) : (
          r.index
        ),
    },
    {
      title: t("results:sample.input"),
      key: "input",
      render: (_v, r) => truncate(r.input_messages[r.input_messages.length - 1]?.content, 80),
    },
    {
      title: t("results:sample.extracted"),
      dataIndex: "extracted",
      render: (v: string | null) => truncate(v ?? "—", 40),
    },
    {
      title: t("results:sample.reference"),
      dataIndex: "reference",
      render: (v: SampleItem["reference"]) => truncate(Array.isArray(v) ? v.join(" | ") : (v ?? "—"), 40),
    },
    {
      title: t("results:sample.score"),
      key: "score",
      render: (_v, r) => {
        const v = scoreNumber(r.score.main_value);
        if (r.score.status === "excluded")
          return <Typography.Text type="secondary">{t("results:status.excluded")}</Typography.Text>;
        if (v == null) return "—";
        const ok = v >= 1;
        return (
          <Space size={4}>
            {ok ? (
              <CheckOutlined style={{ color: "#3ab333" }} aria-label={t("results:sample.right")} />
            ) : (
              <CloseOutlined style={{ color: "#db2e43" }} aria-label={t("results:sample.wrong")} />
            )}
            <span>{Number.isInteger(v) ? v : v.toFixed(3)}</span>
          </Space>
        );
      },
    },
  ];

  const noReviews = samples.error instanceof StudioApiError && samples.error.code === "result.no_reviews";

  return (
    <div>
      <Space wrap style={{ marginBottom: 12, justifyContent: "space-between", width: "100%" }}>
        <Space wrap>
          <Select
            aria-label={t("results:filter.benchmark")}
            style={{ minWidth: 160 }}
            value={benchmark}
            options={scored.map((b) => ({ value: b.ref, label: b.pretty_name ?? b.ref }))}
            onChange={(v: string) => update({ benchmark: v, subset: undefined, error_category: undefined })}
          />
          <Select
            aria-label={t("results:filter.subset")}
            style={{ minWidth: 140 }}
            allowClear
            placeholder={t("results:filter.allSubsets")}
            value={query.subset}
            options={(samples.data?.subsets ?? []).map((s) => ({ value: s, label: s }))}
            onChange={(v?: string) => update({ subset: v })}
          />
          <Checkbox
            checked={!!query.only_wrong}
            onChange={(e) => update({ only_wrong: e.target.checked ? "1" : undefined })}
          >
            {t("results:filter.onlyWrong")}
          </Checkbox>
          <Select
            aria-label={t("results:filter.status")}
            style={{ minWidth: 120 }}
            allowClear
            placeholder={t("results:filter.anyStatus")}
            value={query.status}
            options={STATUSES.map((s) => ({ value: s, label: t(`results:status.${s}`) }))}
            onChange={(v?: string) => update({ status: v })}
          />
          <Input.Search
            allowClear
            aria-label={t("results:filter.search")}
            placeholder={t("results:filter.search")}
            value={q}
            onChange={(e) => setQ(e.target.value)}
            onSearch={(v) => update({ q: v || undefined })}
            style={{ width: 200 }}
          />
        </Space>
        <Dropdown
          menu={{
            items: [
              {
                key: "summary",
                label: (
                  <a href={taskExportUrl(taskId, { what: "summary" })} download>
                    {t("results:export.summary")}
                  </a>
                ),
              },
              {
                key: "samples",
                label: (
                  <a
                    href={taskExportUrl(taskId, {
                      what: "samples",
                      benchmark,
                      subset: query.subset,
                      only_wrong: query.only_wrong,
                    })}
                    download
                  >
                    {t("results:export.samples")}
                  </a>
                ),
              },
            ],
          }}
        >
          <Button icon={<DownloadOutlined aria-hidden />}>{t("results:export.label")}</Button>
        </Dropdown>
      </Space>
      {!noReviews ? (
        <StructuredSummaryPanel
          taskId={taskId}
          benchmark={benchmark}
          poll={false}
          category={query.error_category}
          onCategory={(c) => update({ error_category: c })}
        />
      ) : null}
      {noReviews ? (
        <Alert type="info" showIcon message={t("results:sample.noReviews")} />
      ) : samples.isError ? (
        <ErrorAlert error={samples.error} onRetry={() => void samples.refetch()} />
      ) : samples.isLoading ? (
        <PageSkeleton rows={4} />
      ) : !samples.data?.items.length ? (
        <EmptyState title={query.only_wrong ? t("results:sample.noWrong") : t("results:sample.none")} />
      ) : (
        <Table<SampleItem>
          size="small"
          rowKey={(r) => `${r.benchmark}/${r.subset}/${r.index}`}
          scroll={{ x: "max-content" }}
          dataSource={samples.data.items}
          columns={columns}
          rowClassName={(r) => {
            const v = scoreNumber(r.score.main_value);
            return v != null && v < 1 ? "studio-row-wrong" : "";
          }}
          expandable={{ expandedRowRender: (r) => <SampleDetail s={r} />, expandRowByClick: true }}
          pagination={{
            current: samples.data.page,
            pageSize: samples.data.page_size,
            total: samples.data.total,
            showSizeChanger: false,
            showTotal: (total) => t("common:pagination.total", { total }),
            onChange: (p) => update({ page: String(p) }),
          }}
        />
      )}
    </div>
  );
}
