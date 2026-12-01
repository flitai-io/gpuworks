import { Space, Tag, Typography } from "antd";
import { useTranslation } from "react-i18next";
import type { SampleScore } from "../../api/types";

/** What a code benchmark's sandbox run reported (``score.metadata.execution_result``, e.g. HumanEval). */
type Execution = {
  status?: string;
  tool_name?: string;
  output?: string;
  error?: string;
};

export function executionOf(score: SampleScore): Execution | null {
  const v = score.metadata?.execution_result;
  return v && typeof v === "object" && !Array.isArray(v) ? (v as Execution) : null;
}

function Block({ label, text }: { label: string; text: string }) {
  return (
    <div>
      <Typography.Text type="secondary">{label}</Typography.Text>
      <pre
        style={{
          margin: "4px 0 0",
          maxHeight: 240,
          overflow: "auto",
          fontSize: 12,
          padding: 8,
          borderRadius: 4,
          whiteSpace: "pre-wrap",
          wordBreak: "break-word",
          background: "var(--studio-code-bg)",
        }}
      >
        {text}
      </pre>
    </div>
  );
}

/** The sandbox's verdict on the extracted code: status, standard output and the error (traceback, timeout). */
export function ExecutionResult({ score }: { score: SampleScore }) {
  const { t } = useTranslation();
  const ex = executionOf(score);
  if (!ex) return null;
  const ok = ex.status === "success";
  const timeout = typeof score.metadata?.timeout === "number" ? (score.metadata.timeout as number) : null;
  return (
    <section aria-label={t("sandbox:execution.title")}>
      <Space size={8} wrap>
        <Typography.Text strong>{t("sandbox:execution.title")}</Typography.Text>
        <Tag color={ok ? "green" : "red"}>
          {ok ? t("sandbox:execution.passed") : t("sandbox:execution.failed", { status: ex.status ?? "—" })}
        </Tag>
        {timeout != null ? (
          <Typography.Text type="secondary">{t("sandbox:execution.timeout", { seconds: timeout })}</Typography.Text>
        ) : null}
      </Space>
      {ex.output ? <Block label={t("sandbox:execution.output")} text={ex.output} /> : null}
      {ex.error ? <Block label={t("sandbox:execution.error")} text={ex.error} /> : null}
      {!ex.output && !ex.error ? (
        <div>
          <Typography.Text type="secondary">{t("sandbox:execution.noOutput")}</Typography.Text>
        </div>
      ) : null}
    </section>
  );
}
