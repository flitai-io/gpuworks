import {
  Alert,
  Button,
  Card,
  Col,
  Form,
  Input,
  InputNumber,
  Row,
  Select,
  Space,
  Statistic,
  Table,
  Tag,
  Typography,
} from "antd";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useModels } from "../../api/hooks/queries";
import type { LengthGroup, LengthReport, LengthsRequest, ModelRef, PreviewSet } from "../../api/types";
import { ErrorAlert } from "../ErrorAlert";
import { PageSkeleton } from "../misc";
import { ModelPicker } from "../pickers";
import { useLengths } from "./hooks";
import { LengthHistogram } from "./LengthHistogram";
import { JobProgress } from "./PreviewStatus";

type Mode = NonNullable<LengthsRequest["mode"]>;

/** "模型服务 /tokenize（精确）" and friends. */
export function TokenizerTag({ report }: { report: LengthReport }) {
  const { t } = useTranslation();
  const tk = report.tokenizer;
  if (!tk) return null;
  return (
    <Tag color={tk.source === "estimate" ? "warning" : tk.exact ? "success" : "default"}>
      {t(`preview:tokenizer.${tk.source}`, { name: tk.name })}
      {tk.source !== "estimate" ? ` · ${tk.exact ? t("preview:tokenizer.exact") : t("preview:tokenizer.approx")}` : ""}
    </Tag>
  );
}

/** Over-context warnings of a ready report (null when nothing exceeds). */
export function OverContextAlert({ group, report }: { group: LengthGroup; report: LengthReport }) {
  const { t } = useTranslation();
  const ctx = report.context.length;
  if (!ctx) return null;
  const over = group.over_context ?? 0;
  const budget = group.over_budget ?? 0;
  if (!over && !budget) return null;
  return (
    <Alert
      type={over ? "error" : "warning"}
      showIcon
      message={
        over
          ? t("preview:lengths.overContext", { count: over, context: ctx.toLocaleString() })
          : t("preview:lengths.overBudget", { count: budget, maxTokens: report.max_tokens?.toLocaleString() })
      }
      description={
        over && budget > over
          ? t("preview:lengths.overBudget", { count: budget, maxTokens: report.max_tokens?.toLocaleString() })
          : undefined
      }
    />
  );
}

function Stats({ group, estimate }: { group: LengthGroup; estimate: boolean }) {
  const { t } = useTranslation();
  const tk = group.tokens;
  const ch = group.chars;
  const cell = (key: "p50" | "p90" | "p99" | "max" | "mean", title: string) => (
    <Col xs={12} sm={8} md={4} key={key}>
      <Statistic
        title={title}
        value={tk ? tk[key] : "—"}
        suffix={estimate && tk ? "≈" : undefined}
        formatter={(v) => (typeof v === "number" ? v.toLocaleString() : v)}
      />
      {ch ? (
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          {t("preview:lengths.chars", { count: ch[key] })}
        </Typography.Text>
      ) : null}
    </Col>
  );
  return (
    <Row gutter={[16, 12]} role="group" aria-label={t("preview:lengths.summary")}>
      <Col xs={12} sm={8} md={4}>
        <Statistic title={t("preview:lengths.count")} value={group.count} />
      </Col>
      {cell("p50", "P50")}
      {cell("p90", "P90")}
      {cell("p99", "P99")}
      {cell("max", t("preview:lengths.max"))}
      {cell("mean", t("preview:lengths.mean"))}
    </Row>
  );
}

/** Length distribution of a rendered set: tokenizer choice, percentiles, histogram, per-subset table. */
export function LengthPanel({ set, onShowLongest }: { set: PreviewSet; onShowLongest?: (key: string) => void }) {
  const { t } = useTranslation();
  const models = useModels();
  const firstPlatform = models.data?.groups.find((g) => g.source === "platform")?.models[0]?.ref ?? null;
  const [mode, setMode] = useState<Mode>("auto");
  const [model, setModel] = useState<ModelRef | null | undefined>(undefined);
  const [tokenizerId, setTokenizerId] = useState("");
  const [context, setContext] = useState<number | null>(null);
  const effectiveModel = model === undefined ? (set.model ?? firstPlatform) : model;
  const buildRequest = (): LengthsRequest => ({
    mode,
    model: effectiveModel,
    ...(tokenizerId.trim() ? { tokenizer_id: tokenizerId.trim() } : {}),
  });
  // Without a spec model, wait for the model list so the first count can use the platform model.
  const waiting = !set.model && models.isLoading;
  const [applied, setApplied] = useState<LengthsRequest | null>(null);
  const initial: LengthsRequest | null = waiting ? null : { mode: "auto", model: set.model ?? firstPlatform };
  // Settings apply when the user asks to count again; until then the first (automatic) request stays.
  const request = applied ?? initial;
  const query = useMemo(() => (context ? { context_length: context } : {}), [context]);
  const lengths = useLengths(set.id, request, query);
  const report = lengths.data;

  const settings = (
    <Card size="small">
      <Form layout="vertical" component="div">
        <Row gutter={12}>
          <Col xs={24} md={6}>
            <Form.Item label={t("preview:tokenizer.mode")} htmlFor="preview-tok-mode" style={{ marginBottom: 8 }}>
              <Select
                id="preview-tok-mode"
                value={mode}
                onChange={(v: Mode) => setMode(v)}
                options={(["auto", "endpoint", "local", "estimate"] as Mode[]).map((m) => ({
                  value: m,
                  label: t(`preview:tokenizer.modes.${m}`),
                }))}
              />
            </Form.Item>
          </Col>
          <Col xs={24} md={7}>
            <Form.Item label={t("preview:tokenizer.model")} htmlFor="preview-tok-model" style={{ marginBottom: 8 }}>
              <ModelPicker
                id="preview-tok-model"
                ariaLabel={t("preview:tokenizer.model")}
                value={effectiveModel}
                onChange={(m) => setModel(m)}
              />
            </Form.Item>
          </Col>
          <Col xs={24} md={6}>
            <Form.Item label={t("preview:tokenizer.id")} htmlFor="preview-tok-id" style={{ marginBottom: 8 }}>
              <Input
                id="preview-tok-id"
                placeholder={t("preview:tokenizer.idPlaceholder")}
                value={tokenizerId}
                onChange={(e) => setTokenizerId(e.target.value)}
              />
            </Form.Item>
          </Col>
          <Col xs={24} md={5}>
            <Form.Item label={t("preview:lengths.context")} htmlFor="preview-context" style={{ marginBottom: 8 }}>
              <InputNumber
                id="preview-context"
                min={1}
                style={{ width: "100%" }}
                value={context}
                placeholder={
                  report?.context.length && !context
                    ? String(report.context.length)
                    : t("preview:lengths.contextPlaceholder")
                }
                onChange={(v) => setContext(typeof v === "number" ? v : null)}
              />
            </Form.Item>
          </Col>
        </Row>
        <Button
          onClick={() => {
            const next = buildRequest();
            if (request && JSON.stringify(request) === JSON.stringify(next)) lengths.recount();
            else setApplied(next);
          }}
        >
          {t("preview:lengths.recount")}
        </Button>
      </Form>
    </Card>
  );

  let body: React.ReactNode = null;
  if (lengths.error) body = <ErrorAlert error={lengths.error} onRetry={() => lengths.recount()} />;
  else if (!report) body = <PageSkeleton rows={3} />;
  else if (report.state === "running" && report.job)
    body = (
      <JobProgress job={report.job} onCancel={() => void lengths.cancel()} label={t("preview:lengths.counting")} />
    );
  else if (report.state === "failed") body = <ErrorAlert error={report.error} />;
  else if (report.state === "cancelled") body = <Alert type="info" showIcon message={t("preview:lengths.cancelled")} />;
  else if (report.state === "ready" && report.overall) {
    const tk = report.tokenizer!;
    const estimate = tk.source === "estimate";
    body = (
      <Space direction="vertical" size={12} style={{ width: "100%" }}>
        <Space wrap>
          <TokenizerTag report={report} />
          <Typography.Text type="secondary">{tk.detail}</Typography.Text>
          {report.context.length ? (
            <Typography.Text type="secondary">
              {t("preview:lengths.contextIs", {
                context: report.context.length.toLocaleString(),
                source: t(`preview:contextSource.${report.context.source ?? "user"}`),
              })}
            </Typography.Text>
          ) : null}
        </Space>
        {estimate ? (
          <Alert
            type="warning"
            showIcon
            message={t("preview:tokenizer.estimateWarning")}
            description={
              !tk.attempts.some((a) => !a.ok) ? undefined : (
                <ul style={{ margin: 0, paddingInlineStart: 18 }}>
                  {tk.attempts
                    .filter((a) => !a.ok)
                    .map((a, i) => (
                      <li key={i}>
                        {t(`preview:tokenizer.${a.source}`, { name: a.name ?? "" })}: {a.reason}
                      </li>
                    ))}
                </ul>
              )
            }
          />
        ) : tk.attempts.some((a) => !a.ok) ? (
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            {t("preview:tokenizer.fellBack", {
              reasons: tk.attempts
                .filter((a) => !a.ok)
                .map((a) => `${t(`preview:tokenizer.${a.source}`, { name: a.name ?? "" })}: ${a.reason}`)
                .join("; "),
            })}
          </Typography.Text>
        ) : null}
        {tk.estimated_samples ? (
          <Alert type="info" showIcon message={t("preview:tokenizer.partial", { count: tk.estimated_samples })} />
        ) : null}
        {!report.context.length ? <Alert type="info" showIcon message={t("preview:lengths.noContext")} /> : null}
        <OverContextAlert group={report.overall} report={report} />
        <Stats group={report.overall} estimate={estimate} />
        <LengthHistogram report={report} />
        {report.groups.length > 1 ? (
          <Table<LengthGroup>
            size="small"
            rowKey={(g) => `${g.unit}-${g.subset}`}
            pagination={report.groups.length > 10 ? { pageSize: 10, size: "small" } : false}
            dataSource={report.groups}
            scroll={{ x: "max-content" }}
            aria-label={t("preview:lengths.groups")}
            columns={[
              { title: t("preview:lengths.col.group"), dataIndex: "label" },
              { title: t("preview:lengths.count"), dataIndex: "count" },
              { title: "P50", render: (_, g) => g.tokens?.p50.toLocaleString() ?? "—" },
              { title: "P90", render: (_, g) => g.tokens?.p90.toLocaleString() ?? "—" },
              { title: t("preview:lengths.max"), render: (_, g) => g.tokens?.max.toLocaleString() ?? "—" },
              {
                title: t("preview:lengths.col.over"),
                render: (_, g) =>
                  g.over_context ? (
                    <Typography.Text type="danger">{g.over_context}</Typography.Text>
                  ) : (
                    (g.over_context ?? "—")
                  ),
              },
            ]}
          />
        ) : null}
        {onShowLongest && report.longest.length ? (
          <Button onClick={() => onShowLongest(report.key)}>{t("preview:lengths.showLongest")}</Button>
        ) : null}
      </Space>
    );
  }
  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      {settings}
      {body}
    </Space>
  );
}
