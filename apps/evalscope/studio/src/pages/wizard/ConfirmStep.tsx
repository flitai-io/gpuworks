import { SettingOutlined } from "@ant-design/icons";
import {
  Alert,
  Button,
  Card,
  Descriptions,
  Form,
  Input,
  InputNumber,
  Space,
  Spin,
  Switch,
  Tag,
  Typography,
} from "antd";
import { useTranslation } from "react-i18next";
import { useCatalogBenchmarks, useEndpoints } from "../../api/hooks/queries";
import type { CompileResponse, StudioTaskSpec } from "../../api/types";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { ToolSupportCheck } from "../../components/structured/ToolSupportCheck";
import { OfflinePrepare } from "../../components/OfflinePrepare";
import { offlineMissing } from "../../utils/offline";
import { TaskLengthSummary } from "../../components/preview/TaskLengthSummary";
import { benchmarkLabel, modelRefLabel } from "../../utils/spec";

export function ConfirmStep({
  spec,
  onChange,
  compile,
  compileError,
  compiling,
  onAdvanced,
}: {
  spec: StudioTaskSpec;
  onChange: (s: StudioTaskSpec) => void;
  compile: CompileResponse | undefined;
  compileError: unknown;
  compiling: boolean;
  onAdvanced: () => void;
}) {
  const { t } = useTranslation();
  const endpoints = useEndpoints();
  const catalog = useCatalogBenchmarks({ include_all: true });
  const est = compile?.estimate;
  // The server reports missing datasets as an error (the task would be refused); shown with the
  // preparation steps instead of in the generic error list.
  const isOffline = (w: { code: string }) => w.code === "spec.dataset_offline";
  const offline = [
    ...(compile?.errors.filter(isOffline).map((w) => ({ ...w, blocking: true })) ?? []),
    ...(compile?.warnings.filter(isOffline).map((w) => ({ ...w, blocking: false })) ?? []),
  ];
  const otherWarnings = compile?.warnings.filter((w) => !isOffline(w)) ?? [];
  const otherErrors = compile?.errors.filter((e) => !isOffline(e)) ?? [];
  const setParams = (p: Partial<StudioTaskSpec["params"]>) => onChange({ ...spec, params: { ...spec.params, ...p } });

  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <Card size="small">
        <Form layout="vertical" component="div">
          <Form.Item label={t("wizard:confirm.name")} htmlFor="wizard-name">
            <Input id="wizard-name" value={spec.name} onChange={(e) => onChange({ ...spec, name: e.target.value })} />
          </Form.Item>
        </Form>
        <Descriptions size="small" column={{ xs: 1, md: 2 }} bordered>
          <Descriptions.Item label={t("wizard:confirm.model")}>
            {modelRefLabel(spec.model, endpoints.data?.items)}
          </Descriptions.Item>
          <Descriptions.Item label={t("wizard:confirm.benchmarks")}>
            <Space size={4} wrap>
              {spec.benchmarks.map((b) => (
                <Tag key={b.ref}>
                  {benchmarkLabel(b.ref, catalog.data?.items)}
                  {est ? ` · ${est.per_benchmark.find((x) => x.ref === b.ref)?.samples ?? "?"}` : ""}
                </Tag>
              ))}
            </Space>
          </Descriptions.Item>
          <Descriptions.Item label={t("wizard:confirm.limit")}>
            <Space>
              <InputNumber
                aria-label={t("wizard:confirm.limit")}
                min={1}
                value={spec.params.limit}
                placeholder={t("wizard:confirm.limitAll")}
                onChange={(v) => setParams({ limit: v ?? null })}
              />
              <Typography.Text type="secondary">{t("wizard:confirm.limitHelp")}</Typography.Text>
            </Space>
          </Descriptions.Item>
          <Descriptions.Item label={t("wizard:confirm.estimate")}>
            {/* Until the first /compile answer (including the debounce before it is sent) the estimate is
                still being worked out, not unknown. */}
            {!est && !compileError && (compiling || !compile) ? (
              <Space size={6} role="status">
                <Spin size="small" />
                <Typography.Text type="secondary">{t("wizard:confirm.estimating")}</Typography.Text>
              </Space>
            ) : est ? (
              <span data-testid="estimate">
                {t("wizard:confirm.estimateText", {
                  samples: est.samples,
                  requests: est.model_requests,
                })}
                {est.judge_requests ? ` · ${t("wizard:confirm.judgeRequests", { count: est.judge_requests })}` : ""}
              </span>
            ) : (
              "—"
            )}
          </Descriptions.Item>
        </Descriptions>
      </Card>

      <TaskLengthSummary spec={spec} />

      <Card size="small">
        <Space align="start">
          <Switch
            id="wizard-disable-thinking"
            checked={!!spec.params.disable_thinking}
            onChange={(v) => setParams({ disable_thinking: v })}
            aria-label={t("wizard:confirm.disableThinking")}
          />
          <div>
            <label htmlFor="wizard-disable-thinking">
              <Typography.Text strong>{t("wizard:confirm.disableThinking")}</Typography.Text>
            </label>
            <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
              {t("wizard:confirm.disableThinkingHelp")}
            </Typography.Paragraph>
          </div>
        </Space>
      </Card>

      {compileError ? <ErrorAlert error={compileError} /> : null}
      <ToolSupportCheck spec={spec} />
      {offline.map((w, i) => (
        <Alert
          key={`off-${i}`}
          type={w.blocking ? "error" : "warning"}
          showIcon
          message={errorText(w)}
          description={<OfflinePrepare benchmarks={offlineMissing(w.params)} />}
        />
      ))}
      {otherWarnings.map((w, i) => (
        <Alert key={`w-${i}`} type="warning" showIcon message={errorText(w)} />
      ))}
      {otherErrors.length ? (
        <Alert
          type="error"
          showIcon
          message={t("wizard:confirm.errorsTitle")}
          description={
            <ul style={{ margin: 0, paddingInlineStart: 18 }}>
              {otherErrors.map((e, i) => (
                <li key={i}>{errorText(e)}</li>
              ))}
            </ul>
          }
        />
      ) : null}
      <Button icon={<SettingOutlined aria-hidden />} onClick={onAdvanced}>
        {t("wizard:confirm.advanced")}
      </Button>
    </Space>
  );
}
