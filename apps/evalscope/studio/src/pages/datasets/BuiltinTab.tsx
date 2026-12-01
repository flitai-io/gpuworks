import { Card, Col, Input, Row, Select, Space, Switch, Table, Tag, Typography } from "antd";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useCatalogBenchmarks, useInfo } from "../../api/hooks/queries";
import type { CatalogBenchmark } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { CopyButton } from "../../components/misc";
import { benchmarkSpec } from "../../components/preview/hooks";
import { PreviewButton } from "../../components/preview/QuestionPreviewDrawer";
import { pickLocale } from "../../utils/locale";
import { offlineImage, prepareOfflineCommand } from "../../utils/offline";
import { DatasetCacheCard } from "./DatasetCacheCard";

export function BuiltinTab() {
  const { t } = useTranslation();
  const info = useInfo();
  const [includeAll, setIncludeAll] = useState(false);
  const [text, setText] = useState("");
  const [q, setQ] = useState("");
  const [tag, setTag] = useState<string | undefined>(undefined);
  const seenTags = useRef(new Set<string>());

  // Debounce the free-text search so each keystroke is not a request.
  useEffect(() => {
    const id = setTimeout(() => setQ(text.trim()), 300);
    return () => clearTimeout(id);
  }, [text]);

  const catalog = useCatalogBenchmarks({ include_all: includeAll, q: q || undefined, tag });
  const builtin = (catalog.data?.items ?? []).filter((b) => b.kind === "builtin");
  for (const b of builtin) for (const g of b.tags) seenTags.current.add(g);
  const showCache = info.data?.features.dataset_cache === true;
  const bundled = new Set(info.data?.offline.bundled_benchmarks ?? []);

  const table = (
    <Card size="small">
      <Space wrap style={{ marginBottom: 12 }}>
        <Input.Search
          allowClear
          aria-label={t("datasets:builtin.search")}
          placeholder={t("datasets:builtin.search")}
          style={{ width: 240 }}
          value={text}
          onChange={(e) => setText(e.target.value)}
          onSearch={(v) => setQ(v.trim())}
        />
        <Select
          allowClear
          aria-label={t("datasets:builtin.tag")}
          placeholder={t("datasets:builtin.tag")}
          style={{ minWidth: 160 }}
          value={tag}
          onChange={(v: string | undefined) => setTag(v)}
          options={[...seenTags.current].sort().map((g) => ({ value: g, label: g }))}
        />
        <Space size={6}>
          <Switch checked={includeAll} onChange={setIncludeAll} aria-label={t("datasets:builtin.includeAll")} />
          <Typography.Text>{t("datasets:builtin.includeAll")}</Typography.Text>
        </Space>
      </Space>
      {catalog.error ? <ErrorAlert error={catalog.error} onRetry={() => void catalog.refetch()} /> : null}
      <Table<CatalogBenchmark>
        size="middle"
        rowKey="ref"
        loading={catalog.isLoading || catalog.isFetching}
        scroll={{ x: "max-content" }}
        dataSource={builtin}
        locale={{ emptyText: t("datasets:builtin.empty") }}
        pagination={{ pageSize: 20, hideOnSinglePage: true, showSizeChanger: false }}
        columns={[
          {
            title: t("datasets:builtin.col.name"),
            key: "name",
            render: (_: unknown, b) => (
              <div>
                <Typography.Text strong>{b.pretty_name || b.name}</Typography.Text>
                <div>
                  <Typography.Text type="secondary" code style={{ fontSize: 12 }}>
                    {b.name}
                  </Typography.Text>
                </div>
                {pickLocale(b.description) ? (
                  <Typography.Paragraph
                    type="secondary"
                    ellipsis={{ rows: 1 }}
                    style={{ margin: 0, maxWidth: 360, fontSize: 12 }}
                  >
                    {pickLocale(b.description)}
                  </Typography.Paragraph>
                ) : null}
              </div>
            ),
          },
          {
            title: t("datasets:builtin.col.tags"),
            dataIndex: "tags",
            render: (v: string[]) => (
              <Space size={[4, 4]} wrap>
                {v.map((g) => (
                  <Tag key={g}>{g}</Tag>
                ))}
              </Space>
            ),
          },
          {
            title: t("datasets:builtin.col.samples"),
            dataIndex: "total_samples",
            render: (v: number) => (v ? v.toLocaleString() : "—"),
          },
          {
            title: t("datasets:builtin.col.cache"),
            key: "cache",
            render: (_: unknown, b) =>
              b.cached ? (
                <Space size={2}>
                  <Tag color="success">{t("common:benchmark.cached")}</Tag>
                  {bundled.has(b.name) ? <Tag>{t("datasets:builtin.bundled")}</Tag> : null}
                </Space>
              ) : (
                <Space size={2}>
                  <Tag color="warning">{t("common:benchmark.needsDownload")}</Tag>
                  {b.dataset_id ? (
                    <CopyButton
                      text={prepareOfflineCommand(offlineImage(info.data), [b.name])}
                      label={t("datasets:builtin.copyCommand", { name: b.name })}
                    />
                  ) : null}
                </Space>
              ),
          },
          {
            title: t("datasets:builtin.col.dataset"),
            dataIndex: "dataset_id",
            render: (v: string | null) => (v ? <Typography.Text type="secondary">{v}</Typography.Text> : "—"),
          },
          {
            title: t("datasets:builtin.col.requires"),
            dataIndex: "requires",
            render: (v: CatalogBenchmark["requires"]) =>
              v.length ? (
                <Space size={[4, 4]} wrap>
                  {v.includes("sandbox") ? <Tag color="blue">{t("common:benchmark.needsSandbox")}</Tag> : null}
                  {v.includes("judge") ? <Tag color="purple">{t("common:benchmark.needsJudge")}</Tag> : null}
                </Space>
              ) : (
                "—"
              ),
          },
          {
            title: "",
            key: "preview",
            render: (_: unknown, b) => (
              <PreviewButton
                size="small"
                spec={() => benchmarkSpec([b.ref])}
                title={t("preview:drawerTitle", { name: b.pretty_name || b.name })}
                aria-label={t("preview:buttonAria", { name: b.pretty_name || b.name })}
              />
            ),
          },
        ]}
      />
    </Card>
  );

  if (!showCache) return table;
  return (
    <Row gutter={[16, 16]}>
      <Col xs={24} xl={16}>
        {table}
      </Col>
      <Col xs={24} xl={8}>
        <DatasetCacheCard />
      </Col>
    </Row>
  );
}
