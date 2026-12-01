import { Descriptions, Space, Typography } from "antd";
import { useTranslation } from "react-i18next";
import type { ChatMessage, SampleItem } from "../../api/types";
import { JsonView } from "../../components/misc";
import { ExecutionResult } from "./ExecutionResult";
import type { StructuredCheck } from "../../api/structured";
import { StructuredCheckView } from "../../components/structured/StructuredCheckView";

export function Bubbles({ messages }: { messages: ChatMessage[] }) {
  return (
    <div>
      {messages.map((m, i) => (
        <div key={i} className="studio-bubble">
          <div className="studio-bubble-role">{m.role}</div>
          {m.content}
        </div>
      ))}
    </div>
  );
}

export function SampleDetail({ s }: { s: SampleItem }) {
  const { t } = useTranslation();
  const ref = Array.isArray(s.reference) ? s.reference.join(" | ") : (s.reference ?? "—");
  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      <div>
        <Typography.Text strong>{t("results:sample.input")}</Typography.Text>
        <Bubbles messages={s.input_messages} />
      </div>
      <div>
        <Typography.Text strong>{t("results:sample.output")}</Typography.Text>
        <div className="studio-bubble">{s.output || "—"}</div>
      </div>
      <Descriptions size="small" column={{ xs: 1, md: 2 }} bordered>
        <Descriptions.Item label={t("results:sample.extracted")}>{s.extracted ?? "—"}</Descriptions.Item>
        <Descriptions.Item label={t("results:sample.reference")}>{ref}</Descriptions.Item>
        <Descriptions.Item label={t("results:sample.scores")}>
          {Object.entries(s.score.values)
            .map(([k, v]) => `${k}=${v ?? "—"}`)
            .join(", ")}
        </Descriptions.Item>
        <Descriptions.Item label={t("results:sample.status")}>
          {t(`results:status.${s.score.status}`)}
        </Descriptions.Item>
        {s.score.explanation ? (
          <Descriptions.Item label={t("results:sample.explanation")} span={2}>
            {s.score.explanation}
          </Descriptions.Item>
        ) : null}
        {s.score.judge ? (
          <Descriptions.Item label={t("results:sample.judge")} span={2}>
            {s.score.judge.verdict ? (
              <Typography.Text strong>{String(s.score.judge.verdict)} · </Typography.Text>
            ) : null}
            {String(s.score.judge.reasoning ?? "")}
          </Descriptions.Item>
        ) : null}
        {s.perf ? (
          <Descriptions.Item label={t("results:sample.perf")} span={2}>
            {t("results:sample.perfText", {
              latency: s.perf.latency_s?.toFixed(2) ?? "—",
              input: s.perf.input_tokens ?? "—",
              output: s.perf.output_tokens ?? "—",
            })}
          </Descriptions.Item>
        ) : null}
      </Descriptions>
      <ExecutionResult score={s.score} />
      {s.score.metadata?.structured ? (
        <StructuredCheckView check={s.score.metadata.structured as StructuredCheck} reference={s.reference} />
      ) : null}
      {s.source_row ? (
        <div>
          <Typography.Text strong>{t("results:sample.sourceRow")}</Typography.Text>
          <JsonView value={s.source_row} />
        </div>
      ) : null}
    </Space>
  );
}
