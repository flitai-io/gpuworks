import { Alert, Card, Checkbox, Form, Select, Switch, Table, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { useEndpoints, useSuites } from "../../api/hooks/queries";
import type { BatchSpec, StudioTaskSpec } from "../../api/types";
import { ModelMultiPicker } from "../../components/pickers";
import { pickLocale } from "../../utils/locale";
import { modelRefLabel } from "../../utils/spec";

export const BATCH_LIMIT = 50;

export function batchCount(batch: BatchSpec | null): number {
  if (!batch) return 0;
  return batch.models.length * (batch.suite_ids.length + (batch.benchmark_sets?.length ?? 0));
}

export function BatchSection({
  batch,
  spec,
  onChange,
}: {
  batch: BatchSpec | null;
  spec: StudioTaskSpec;
  onChange: (b: BatchSpec | null) => void;
}) {
  const { t } = useTranslation();
  const suites = useSuites();
  const endpoints = useEndpoints();
  const n = batchCount(batch);
  const useForm = !!batch?.benchmark_sets?.length;

  const rows = batch
    ? batch.models.flatMap((m) => [
        ...batch.suite_ids.map((sid) => {
          const s = suites.data?.items.find((x) => x.id === sid);
          return {
            key: `${modelRefLabel(m)}|${sid}`,
            model: modelRefLabel(m, endpoints.data?.items),
            what: s ? pickLocale(s.name) : sid,
            samples: s?.estimate.samples ?? null,
          };
        }),
        ...(batch.benchmark_sets ?? []).map((set, i) => ({
          key: `${modelRefLabel(m)}|set${i}`,
          model: modelRefLabel(m, endpoints.data?.items),
          what: t("templates:batch.formBenchmarks", { count: set.length }),
          samples: null as number | null,
        })),
      ])
    : [];

  return (
    <Card
      size="small"
      title={t("templates:batch.title")}
      extra={
        <Switch
          aria-label={t("templates:batch.enable")}
          checked={!!batch}
          onChange={(on) =>
            onChange(
              on
                ? {
                    models: spec.model ? [spec.model] : [],
                    suite_ids: spec.suite_id ? [spec.suite_id] : [],
                    benchmark_sets: [],
                  }
                : null,
            )
          }
        />
      }
    >
      {!batch ? (
        <Typography.Text type="secondary">{t("templates:batch.help")}</Typography.Text>
      ) : (
        <Form layout="vertical" component="div">
          <Form.Item label={t("templates:batch.models")} htmlFor="batch-models" required>
            <ModelMultiPicker
              id="batch-models"
              ariaLabel={t("templates:batch.models")}
              value={batch.models}
              onChange={(models) => onChange({ ...batch, models })}
            />
          </Form.Item>
          <Form.Item label={t("templates:batch.suites")} htmlFor="batch-suites">
            <Select
              id="batch-suites"
              mode="multiple"
              aria-label={t("templates:batch.suites")}
              value={batch.suite_ids}
              options={(suites.data?.items ?? [])
                .filter((s) => s.benchmarks.length)
                .map((s) => ({ value: s.id, label: pickLocale(s.name), disabled: !s.available }))}
              onChange={(suite_ids: string[]) => onChange({ ...batch, suite_ids })}
            />
          </Form.Item>
          <Checkbox
            checked={useForm}
            onChange={(e) => onChange({ ...batch, benchmark_sets: e.target.checked ? [spec.benchmarks] : [] })}
          >
            {t("templates:batch.includeForm", { count: spec.benchmarks.length })}
          </Checkbox>
          <Typography.Paragraph style={{ marginTop: 12 }} strong>
            {t("templates:batch.preview", {
              models: batch.models.length,
              groups: batch.suite_ids.length + (batch.benchmark_sets?.length ?? 0),
              count: n,
            })}
          </Typography.Paragraph>
          {n > BATCH_LIMIT ? <Alert type="error" showIcon message={t("errors:task.batch_too_large")} /> : null}
          {rows.length ? (
            <Table
              size="small"
              pagination={false}
              scroll={{ x: "max-content" }}
              dataSource={rows}
              columns={[
                { title: t("templates:batch.colModel"), dataIndex: "model" },
                { title: t("templates:batch.colSuite"), dataIndex: "what" },
                {
                  title: t("templates:batch.colSamples"),
                  dataIndex: "samples",
                  render: (v: number | null) => v ?? "—",
                },
              ]}
            />
          ) : null}
        </Form>
      )}
    </Card>
  );
}
