import { Space, Spin, Typography } from "antd";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { renderJudge, type JudgeInput } from "../../api/endpoints/custom";
import type { JudgeRenderResponse, JudgeSample } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { SampleFields } from "./JudgeSampleFields";

const DEBOUNCE_MS = 300;
const MONO = "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace";

const blockStyle = {
  margin: 0,
  padding: 8,
  borderRadius: 2,
  background: "var(--studio-code-bg)",
  whiteSpace: "pre-wrap" as const,
  wordBreak: "break-word" as const,
  fontFamily: MONO,
  fontSize: 12,
};

/** Splits `full_prompt` into the user's prompt and the auto-appended reply format. */
function splitPrompt(r: JudgeRenderResponse): [string, string] {
  if (r.format_instruction && r.full_prompt.endsWith(r.format_instruction))
    return [r.full_prompt.slice(0, r.full_prompt.length - r.format_instruction.length), r.format_instruction];
  return [r.full_prompt, ""];
}

/** Debounced `POST /judges/render` of the unsaved template against an editable sample. */
export function JudgePreviewPanel({ template }: { template: JudgeInput }) {
  const { t } = useTranslation();
  const [sample, setSample] = useState<JudgeSample>(() => ({
    question: t("scoring:judge.preview.sample.question"),
    pred: t("scoring:judge.preview.sample.pred"),
    gold: t("scoring:judge.preview.sample.gold"),
  }));
  const [data, setData] = useState<JudgeRenderResponse | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [loading, setLoading] = useState(true);
  const seq = useRef(0);
  const key = JSON.stringify([template, sample]);

  useEffect(() => {
    const mine = ++seq.current;
    setLoading(true);
    const h = setTimeout(() => {
      renderJudge(template, sample)
        .then((r) => {
          if (mine !== seq.current) return;
          setData(r);
          setError(null);
        })
        .catch((e: unknown) => {
          if (mine !== seq.current) return;
          setError(e);
        })
        .finally(() => {
          if (mine === seq.current) setLoading(false);
        });
    }, DEBOUNCE_MS);
    return () => clearTimeout(h);
    // `key` captures template + sample; including the objects would re-fire every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key]);

  const [body, format] = data ? splitPrompt(data) : ["", ""];

  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      <Typography.Text type="secondary">{t("scoring:judge.preview.help")}</Typography.Text>
      <SampleFields value={sample} onChange={setSample} />
      {error ? <ErrorAlert error={error} compact /> : null}
      <Spin spinning={loading && !!data}>
        {data ? (
          <Space direction="vertical" size={8} style={{ width: "100%" }}>
            {data.system_prompt ? (
              <div>
                <Typography.Text strong>{t("scoring:judge.preview.system")}</Typography.Text>
                <pre style={blockStyle}>{data.system_prompt}</pre>
              </div>
            ) : null}
            <div>
              <Typography.Text strong>{t("scoring:judge.preview.fullPrompt")}</Typography.Text>
              <pre style={blockStyle} aria-label={t("scoring:judge.preview.fullPrompt")}>
                {body}
                {format ? (
                  <span
                    data-testid="format-instruction"
                    title={t("scoring:judge.preview.formatTitle")}
                    style={{ background: "rgba(255, 176, 74, 0.28)" }}
                  >
                    {format}
                  </span>
                ) : null}
              </pre>
              {format ? (
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  {t("scoring:judge.preview.formatLegend")}
                </Typography.Text>
              ) : null}
            </div>
          </Space>
        ) : loading ? (
          <Spin />
        ) : null}
      </Spin>
    </Space>
  );
}
