import { PlusOutlined } from "@ant-design/icons";
import { useQueryClient } from "@tanstack/react-query";
import { App, Button, Card, Input, Space, Table, Tabs, Tag } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { deleteTemplate, duplicateTemplate } from "../../api/endpoints/library";
import { useCatalogBenchmarks, useTemplates } from "../../api/hooks/queries";
import type { TemplateKind, TemplateSummary } from "../../api/types";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { ConfirmDelete, EmptyState, PageHeader, PageSkeleton, RelativeTime } from "../../components/misc";
import { benchmarkLabel } from "../../utils/spec";

export default function TemplatesPage() {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const [sp, setSp] = useSearchParams();
  const kind = (sp.get("kind") === "draft" ? "draft" : "template") as TemplateKind;
  const [q, setQ] = useState(sp.get("q") ?? "");
  const page = Number(sp.get("page") ?? 1);
  const list = useTemplates({ kind, q: sp.get("q") ?? undefined, page, page_size: 20 });
  const catalog = useCatalogBenchmarks({ include_all: true });

  const update = (patch: Record<string, string | undefined>) => {
    const next = new URLSearchParams(sp);
    for (const [k, v] of Object.entries(patch)) {
      if (v) next.set(k, v);
      else next.delete(k);
    }
    if (!("page" in patch)) next.delete("page");
    setSp(next, { replace: true });
  };

  const refresh = () => void qc.invalidateQueries({ queryKey: ["templates"] });

  return (
    <>
      <PageHeader
        title={t("templates:title")}
        sub={t("templates:subtitle")}
        extra={
          <Button type="primary" icon={<PlusOutlined aria-hidden />} onClick={() => navigate("/templates/new")}>
            {t("templates:new")}
          </Button>
        }
      />
      <Card size="small">
        <Tabs
          activeKey={kind}
          onChange={(k) => update({ kind: k === "draft" ? "draft" : undefined })}
          items={[
            { key: "template", label: t("templates:kind.template") },
            { key: "draft", label: t("templates:kind.draft") },
          ]}
        />
        <Input.Search
          allowClear
          aria-label={t("templates:search")}
          placeholder={t("templates:search")}
          value={q}
          onChange={(e) => setQ(e.target.value)}
          onSearch={(v) => update({ q: v || undefined })}
          style={{ width: 260, marginBottom: 12 }}
        />
        {list.isLoading ? (
          <PageSkeleton />
        ) : list.isError ? (
          <ErrorAlert error={list.error} onRetry={() => void list.refetch()} />
        ) : !list.data?.items.length ? (
          <EmptyState
            title={kind === "draft" ? t("templates:empty.drafts") : t("templates:empty.templates")}
            description={t("templates:empty.help")}
            action={
              <Button type="primary" onClick={() => navigate("/templates/new")}>
                {t("templates:new")}
              </Button>
            }
          />
        ) : (
          <Table<TemplateSummary>
            rowKey="id"
            size="small"
            scroll={{ x: "max-content" }}
            dataSource={list.data.items}
            pagination={{
              current: list.data.page,
              pageSize: list.data.page_size,
              total: list.data.total,
              showSizeChanger: false,
              onChange: (p) => update({ page: String(p) }),
            }}
            columns={[
              {
                title: t("templates:col.name"),
                dataIndex: "name",
                render: (v: string, r) => (
                  <Space>
                    <Link to={`/templates/${r.id}`}>{v}</Link>
                    {r.has_batch ? <Tag color="blue">{t("templates:batchTag")}</Tag> : null}
                  </Space>
                ),
              },
              { title: t("templates:col.model"), dataIndex: "model_label", render: (v: string) => v || "—" },
              {
                title: t("templates:col.benchmarks"),
                dataIndex: "benchmark_refs",
                render: (v: string[]) => v.map((r) => benchmarkLabel(r, catalog.data?.items)).join(", ") || "—",
              },
              {
                title: t("templates:col.updated"),
                dataIndex: "updated_at",
                render: (v: string) => <RelativeTime iso={v} />,
              },
              {
                title: t("tasks:col.actions"),
                key: "a",
                render: (_v, r) => (
                  <Space size={4} wrap>
                    <Button size="small" onClick={() => navigate(`/templates/${r.id}`)}>
                      {t("common:action.edit")}
                    </Button>
                    <Button size="small" onClick={() => navigate(`/new?from=${r.id}`)}>
                      {t("templates:startFrom")}
                    </Button>
                    <Button
                      size="small"
                      onClick={async () => {
                        try {
                          const copy = await duplicateTemplate(r.id);
                          refresh();
                          message.success(t("templates:duplicated"));
                          navigate(`/templates/${copy.id}`);
                        } catch (e) {
                          message.error(errorText(e));
                        }
                      }}
                    >
                      {t("common:action.duplicate")}
                    </Button>
                    <ConfirmDelete
                      onConfirm={async () => {
                        try {
                          await deleteTemplate(r.id);
                          message.success(t("templates:deleted"));
                        } catch (e) {
                          message.error(errorText(e));
                        } finally {
                          refresh();
                        }
                      }}
                    >
                      <Button size="small" danger>
                        {t("common:action.delete")}
                      </Button>
                    </ConfirmDelete>
                  </Space>
                ),
              },
            ]}
          />
        )}
      </Card>
    </>
  );
}
