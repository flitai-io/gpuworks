import { PlusOutlined } from "@ant-design/icons";
import { useQueryClient } from "@tanstack/react-query";
import { App, Button, Card, Space, Table, Tag, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router-dom";
import { deleteJudge } from "../../api/endpoints/custom";
import { qk, useEndpoints, useJudges } from "../../api/hooks/queries";
import type { JudgeTemplate } from "../../api/types";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { EmptyState, PageSkeleton } from "../../components/misc";
import { pickLocale } from "../../utils/locale";
import { modelRefLabel } from "../../utils/spec";
import { BuiltinTags, enc, LibraryActions } from "./shared";

export function JudgesTab() {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const q = useJudges();
  const endpoints = useEndpoints();

  if (q.isLoading) return <PageSkeleton />;
  if (q.isError) return <ErrorAlert error={q.error} onRetry={() => void q.refetch()} />;
  const items = q.data?.items ?? [];

  const newButton = (
    <Button type="primary" icon={<PlusOutlined aria-hidden />} onClick={() => navigate("/scoring/judges/new")}>
      {t("scoring:judge.new")}
    </Button>
  );

  const remove = async (x: JudgeTemplate) => {
    try {
      await deleteJudge(x.id);
      void qc.invalidateQueries({ queryKey: qk.judges });
      message.success(t("scoring:common.deleted"));
    } catch (e) {
      message.error(errorText(e));
    }
  };

  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
        {t("scoring:judge.intro")}
      </Typography.Paragraph>
      <Card extra={items.length ? newButton : undefined}>
        {items.length === 0 ? (
          <EmptyState
            title={t("scoring:judge.empty.title")}
            description={t("scoring:judge.empty.description")}
            action={newButton}
          />
        ) : (
          <Table<JudgeTemplate>
            rowKey="id"
            dataSource={items}
            pagination={false}
            scroll={{ x: "max-content" }}
            columns={[
              {
                title: t("scoring:common.col.name"),
                render: (_, x) => (
                  <Space size={4} wrap>
                    <Link to={`/scoring/judges/${enc(x.id)}`}>{pickLocale(x.name)}</Link>
                    {x.builtin ? <BuiltinTags /> : null}
                  </Space>
                ),
              },
              {
                title: t("scoring:judge.col.type"),
                render: (_, x) => (
                  <Tag color={x.score_type === "pattern" ? "blue" : "purple"}>
                    {t(`scoring:judge.type.${x.score_type}`)}
                  </Tag>
                ),
              },
              {
                title: t("scoring:judge.col.scale"),
                align: "right",
                render: (_, x) => (x.score_type === "pattern" ? x.labels.length : "—"),
              },
              {
                title: t("scoring:judge.col.model"),
                render: (_, x) =>
                  x.default_judge_model ? (
                    modelRefLabel(x.default_judge_model, endpoints.data?.items)
                  ) : (
                    <Typography.Text type="secondary">{t("scoring:judge.noModel")}</Typography.Text>
                  ),
              },
              {
                title: t("scoring:common.col.description"),
                render: (_, x) => pickLocale(x.description) || <Typography.Text type="secondary">—</Typography.Text>,
              },
              {
                title: t("scoring:common.col.actions"),
                render: (_, x) => (
                  <LibraryActions
                    label={pickLocale(x.name)}
                    builtin={x.builtin}
                    editTo={`/scoring/judges/${enc(x.id)}`}
                    saveAsTo={`/scoring/judges/new?from=${enc(x.id)}`}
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
