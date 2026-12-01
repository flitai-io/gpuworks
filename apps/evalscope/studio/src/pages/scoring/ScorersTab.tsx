import { PlusOutlined } from "@ant-design/icons";
import { useQueryClient } from "@tanstack/react-query";
import { App, Button, Card, Space, Table, Tag, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router-dom";
import { deleteScorer } from "../../api/endpoints/custom";
import { qk, useScorers } from "../../api/hooks/queries";
import type { ScorerSummary } from "../../api/types";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { EmptyState, PageSkeleton } from "../../components/misc";
import { enc, LibraryActions } from "./shared";

export function ScorersTab() {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const q = useScorers();

  if (q.isLoading) return <PageSkeleton />;
  if (q.isError) return <ErrorAlert error={q.error} onRetry={() => void q.refetch()} />;
  const items = q.data?.items ?? [];

  const newButton = (
    <Button type="primary" icon={<PlusOutlined aria-hidden />} onClick={() => navigate("/scoring/scorers/new")}>
      {t("scoring:scorer.new")}
    </Button>
  );

  const remove = async (x: ScorerSummary) => {
    try {
      await deleteScorer(x.name);
      void qc.invalidateQueries({ queryKey: qk.scorers });
      message.success(t("scoring:common.deleted"));
    } catch (e) {
      // 409 studio.in_use names who still references the scorer.
      message.error(errorText(e));
    }
  };

  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
        {t("scoring:scorer.intro")}
      </Typography.Paragraph>
      <Card extra={items.length ? newButton : undefined}>
        {items.length === 0 ? (
          <EmptyState
            title={t("scoring:scorer.empty.title")}
            description={t("scoring:scorer.empty.description")}
            action={newButton}
          />
        ) : (
          <Table<ScorerSummary>
            rowKey="name"
            dataSource={items}
            pagination={false}
            scroll={{ x: "max-content" }}
            columns={[
              {
                title: t("scoring:common.col.name"),
                render: (_, x) => <Link to={`/scoring/scorers/${enc(x.name)}`}>{x.name}</Link>,
              },
              {
                title: t("scoring:scorer.col.reportMetric"),
                render: (_, x) => <Typography.Text code>{x.report_metric}</Typography.Text>,
              },
              {
                title: t("scoring:common.col.description"),
                render: (_, x) => x.description || <Typography.Text type="secondary">—</Typography.Text>,
              },
              {
                title: t("scoring:scorer.col.usedBy"),
                render: (_, x) => {
                  const used = [
                    ...x.used_by.benchmarks.map((n) => ({
                      key: `b:${n}`,
                      label: t("scoring:scorer.usedBenchmark", { name: n }),
                    })),
                    ...x.used_by.templates.map((n) => ({
                      key: `t:${n}`,
                      label: t("scoring:scorer.usedTemplate", { name: n }),
                    })),
                  ];
                  return used.length ? (
                    <Space size={[4, 4]} wrap>
                      {used.map((u) => (
                        <Tag key={u.key}>{u.label}</Tag>
                      ))}
                    </Space>
                  ) : (
                    <Typography.Text type="secondary">{t("scoring:scorer.unused")}</Typography.Text>
                  );
                },
              },
              {
                title: t("scoring:common.col.actions"),
                render: (_, x) => (
                  <LibraryActions
                    label={x.name}
                    builtin={false}
                    editTo={`/scoring/scorers/${enc(x.name)}`}
                    onDelete={() => remove(x)}
                  />
                ),
              },
            ]}
          />
        )}
      </Card>
    </Space>
  );
}
