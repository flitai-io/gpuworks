import { UndoOutlined } from "@ant-design/icons";
import { Button, Col, Form, Input, InputNumber, Row, Switch, Tag, Tooltip, Typography } from "antd";
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { SpecParams } from "../../api/types";
import { OVERRIDE_TO_PARAM } from "../../utils/spec";

type Props = {
  params: SpecParams;
  onChange: (p: SpecParams) => void;
  overridden?: Set<keyof SpecParams>;
  onRevertOverride?: (path: string) => void;
  idPrefix: string;
};

function overridePathFor(key: keyof SpecParams): string | undefined {
  return Object.entries(OVERRIDE_TO_PARAM).find(([, v]) => v === key)?.[0];
}

export function ParamsSection({ params, onChange, overridden, onRevertOverride, idPrefix }: Props) {
  const { t } = useTranslation();
  const [extraText, setExtraText] = useState(() =>
    Object.keys(params.generation_extra ?? {}).length ? JSON.stringify(params.generation_extra, null, 2) : "",
  );
  const [extraError, setExtraError] = useState<string | null>(null);
  const set = <K extends keyof SpecParams>(k: K, v: SpecParams[K]) => onChange({ ...params, [k]: v });

  const label = (key: keyof SpecParams, text: string, help?: string): ReactNode => (
    <span>
      {help ? <Tooltip title={help}>{text}</Tooltip> : text}
      {overridden?.has(key) ? (
        <>
          <Tag color="orange" style={{ marginInlineStart: 6 }}>
            {t("templates:form.overriddenInYaml")}
          </Tag>
          {onRevertOverride && overridePathFor(key) ? (
            <Button
              size="small"
              type="link"
              icon={<UndoOutlined aria-hidden />}
              onClick={() => onRevertOverride(overridePathFor(key)!)}
              aria-label={t("templates:form.revertOverride", { field: text })}
            />
          ) : null}
        </>
      ) : null}
    </span>
  );

  const num = (
    key: keyof SpecParams,
    text: string,
    opts: { min?: number; max?: number; step?: number; help?: string; nullable?: boolean } = {},
  ) => (
    <Col xs={24} sm={12} md={8} key={key}>
      <Form.Item label={label(key, text, opts.help)} htmlFor={`${idPrefix}-${key}`}>
        <InputNumber
          id={`${idPrefix}-${key}`}
          style={{ width: "100%" }}
          min={opts.min}
          max={opts.max}
          step={opts.step}
          value={params[key] as number | null}
          placeholder={opts.nullable ? t("templates:form.unset") : undefined}
          onChange={(v) => set(key, (v ?? (opts.nullable ? null : params[key])) as never)}
        />
      </Form.Item>
    </Col>
  );

  const toggle = (key: "disable_thinking" | "ignore_errors" | "analysis_report", text: string, help: string) => (
    <Col xs={24} md={8} key={key}>
      <Form.Item label={label(key, text)} help={help}>
        <Switch aria-label={text} checked={!!params[key]} onChange={(v) => set(key, v)} />
      </Form.Item>
    </Col>
  );

  return (
    <>
      <Row gutter={16}>
        {num("limit", t("templates:form.limit"), { min: 1, help: t("templates:form.limitHelp"), nullable: true })}
        {num("eval_batch_size", t("templates:form.batchSize"), {
          min: 1,
          max: 256,
          help: t("templates:form.batchSizeHelp"),
        })}
        {num("timeout", t("templates:form.timeout"), { min: 1, help: t("templates:form.timeoutHelp") })}
        {num("max_tokens", t("templates:form.maxTokens"), {
          min: 1,
          nullable: true,
          help: t("templates:form.maxTokensHelp"),
        })}
        {num("temperature", t("templates:form.temperature"), { min: 0, max: 2, step: 0.1, nullable: true })}
        {num("top_p", t("templates:form.topP"), { min: 0, max: 1, step: 0.05, nullable: true })}
        {num("repeats", t("templates:form.repeats"), { min: 1, max: 32 })}
        {num("seed", t("templates:form.seed"), {})}
      </Row>
      <Row gutter={16}>
        {toggle("disable_thinking", t("templates:form.disableThinking"), t("templates:form.disableThinkingHelp"))}
        {toggle("ignore_errors", t("templates:form.ignoreErrors"), t("templates:form.ignoreErrorsHelp"))}
        {toggle("analysis_report", t("templates:form.analysisReport"), t("templates:form.analysisReportHelp"))}
      </Row>
      <Form.Item
        label={t("templates:form.generationExtra")}
        htmlFor={`${idPrefix}-gen-extra`}
        validateStatus={extraError ? "error" : undefined}
        help={extraError ?? t("templates:form.generationExtraHelp")}
      >
        <Input.TextArea
          id={`${idPrefix}-gen-extra`}
          autoSize={{ minRows: 2, maxRows: 8 }}
          value={extraText}
          placeholder='{"presence_penalty": 0.5}'
          style={{ fontFamily: "monospace" }}
          onChange={(e) => {
            const text = e.target.value;
            setExtraText(text);
            if (!text.trim()) {
              setExtraError(null);
              set("generation_extra", {});
              return;
            }
            try {
              const v = JSON.parse(text) as unknown;
              if (!v || typeof v !== "object" || Array.isArray(v)) throw new Error("object");
              setExtraError(null);
              set("generation_extra", v as Record<string, unknown>);
            } catch {
              setExtraError(t("templates:form.jsonObjectRequired"));
            }
          }}
        />
      </Form.Item>
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        {t("templates:form.paramsNote")}
      </Typography.Text>
    </>
  );
}
