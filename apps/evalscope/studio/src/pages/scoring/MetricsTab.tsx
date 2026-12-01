import { Alert, Card, Space, Table, Tag, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { useMetricsCatalog } from "../../api/hooks/queries";
import type { MetricInfo } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { EmptyState, PageSkeleton } from "../../components/misc";
import { pickLocale } from "../../utils/locale";

export function MetricsTab() {
  const { t } = useTranslation();
  const q = useMetricsCatalog();

  if (q.isLoading) return <PageSkeleton />;
  if (q.isError) return <ErrorAlert error={q.error} onRetry={() => void q.refetch()} />;
  const items = q.data?.items ?? [];
  const reportNames = q.data?.report_names ?? [];

  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <Alert
        type="info"
        showIcon
        message={t("scoring:metrics.intro")}
        description={
          <Space direction="vertical" size={4}>
            <span>{t("scoring:metrics.reportNamesHelp")}</span>
            <Space size={[4, 4]} wrap aria-label={t("scoring:metrics.reportNamesLabel")}>
              {reportNames.map((n) => (
                <Tag key={n}>{n}</Tag>
              ))}
            </Space>
          </Space>
        }
      />
      <Card>
        {items.length === 0 ? (
          <EmptyState title={t("scoring:metrics.empty.title")} description={t("scoring:metrics.empty.description")} />
        ) : (
          <Table<MetricInfo>
            rowKey="name"
            dataSource={items}
            pagination={false}
            scroll={{ x: "max-content" }}
            columns={[
              {
                title: t("scoring:metrics.col.name"),
                dataIndex: "name",
                render: (n: string) => <Typography.Text code>{n}</Typography.Text>,
              },
              {
                title: t("scoring:metrics.col.aliases"),
                dataIndex: "aliases",
                render: (a: string[]) =>
                  a.length ? (
                    a.map((x) => <Tag key={x}>{x}</Tag>)
                  ) : (
                    <Typography.Text type="secondary">—</Typography.Text>
                  ),
              },
              {
                title: t("scoring:metrics.col.range"),
                dataIndex: "range",
                render: (r: [number, number]) => `${r[0]} – ${r[1]}`,
              },
              {
                title: t("scoring:metrics.col.direction"),
                dataIndex: "direction",
                render: (d: MetricInfo["direction"]) => (
                  <Tag color={d === "higher_is_better" ? "green" : "orange"}>{t(`scoring:metrics.direction.${d}`)}</Tag>
                ),
              },
              {
                title: t("scoring:metrics.col.appliesTo"),
                dataIndex: "applies_to",
                render: (a: MetricInfo["applies_to"]) =>
                  a.map((x) => <Tag key={x}>{t(`scoring:metrics.type.${x}`)}</Tag>),
              },
              {
                title: t("scoring:metrics.col.args"),
                dataIndex: "args",
                render: (args: MetricInfo["args"]) =>
                  args.length ? (
                    <Space size={[4, 4]} wrap>
                      {args.map((a) => (
                        <Typography.Text key={a.name} code>
                          {a.default === undefined ? a.name : `${a.name}=${String(a.default)}`}
                        </Typography.Text>
                      ))}
                    </Space>
                  ) : (
                    <Typography.Text type="secondary">—</Typography.Text>
                  ),
              },
              {
                title: t("scoring:metrics.col.description"),
                dataIndex: "description",
                render: (d: MetricInfo["description"]) => pickLocale(d),
              },
            ]}
          />
        )}
      </Card>
    </Space>
  );
}
