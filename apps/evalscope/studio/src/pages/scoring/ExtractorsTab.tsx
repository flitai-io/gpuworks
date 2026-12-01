import { PlusOutlined } from "@ant-design/icons";
import { useQueryClient } from "@tanstack/react-query";
import { App, Button, Card, Space, Table, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router-dom";
import { deleteExtractor } from "../../api/endpoints/custom";
import { qk, useExtractors } from "../../api/hooks/queries";
import type { Extractor } from "../../api/types";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { EmptyState, PageSkeleton } from "../../components/misc";
import { pickLocale } from "../../utils/locale";
import { BuiltinTags, enc, LibraryActions } from "./shared";

export function ExtractorsTab() {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const q = useExtractors();

  if (q.isLoading) return <PageSkeleton />;
  if (q.isError) return <ErrorAlert error={q.error} onRetry={() => void q.refetch()} />;
  const items = q.data?.items ?? [];

  const newButton = (
    <Button type="primary" icon={<PlusOutlined aria-hidden />} onClick={() => navigate("/scoring/extractors/new")}>
      {t("scoring:extractor.new")}
    </Button>
  );

  const remove = async (x: Extractor) => {
    try {
      await deleteExtractor(x.id);
      void qc.invalidateQueries({ queryKey: qk.extractors });
      message.success(t("scoring:common.deleted"));
    } catch (e) {
      message.error(errorText(e));
    }
  };

  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
        {t("scoring:extractor.intro")}
      </Typography.Paragraph>
      <Card extra={items.length ? newButton : undefined}>
        {items.length === 0 ? (
          <EmptyState
            title={t("scoring:extractor.empty.title")}
            description={t("scoring:extractor.empty.description")}
            action={newButton}
          />
        ) : (
          <Table<Extractor>
            rowKey="id"
            dataSource={items}
            pagination={false}
            scroll={{ x: "max-content" }}
            columns={[
              {
                title: t("scoring:common.col.name"),
                render: (_, x) => (
                  <Space size={4} wrap>
                    <Link to={`/scoring/extractors/${enc(x.id)}`}>{pickLocale(x.name)}</Link>
                    {x.builtin ? <BuiltinTags /> : null}
                  </Space>
                ),
              },
              {
                title: t("scoring:extractor.col.steps"),
                render: (_, x) => (
                  <Typography.Text code>{x.filters.map((f) => f.name).join(" → ") || "—"}</Typography.Text>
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
                    editTo={`/scoring/extractors/${enc(x.id)}`}
                    saveAsTo={`/scoring/extractors/new?from=${enc(x.id)}`}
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
