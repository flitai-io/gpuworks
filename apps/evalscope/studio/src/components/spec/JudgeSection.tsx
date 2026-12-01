import { Col, Form, Row, Select, Switch, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { useJudges } from "../../api/hooks/queries";
import type { JudgeStrategy, StudioTaskSpec } from "../../api/types";
import { pickLocale } from "../../utils/locale";
import { ModelPicker } from "../pickers";

const STRATEGIES: JudgeStrategy[] = ["auto", "llm", "llm_recall", "rule"];

export function JudgeSection({
  spec,
  onChange,
  idPrefix,
}: {
  spec: StudioTaskSpec;
  onChange: (s: StudioTaskSpec) => void;
  idPrefix: string;
}) {
  const { t } = useTranslation();
  const judges = useJudges();
  const judge = spec.scoring.judge;
  const setJudge = (j: StudioTaskSpec["scoring"]["judge"]) =>
    onChange({ ...spec, scoring: { ...spec.scoring, judge: j } });
  const tpl = judges.data?.items.find((j) => j.id === judge?.template_id);

  return (
    <>
      <Form.Item label={t("templates:form.useJudge")} help={t("templates:form.useJudgeHelp")}>
        <Switch
          aria-label={t("templates:form.useJudge")}
          checked={!!judge}
          onChange={(on) =>
            setJudge(
              on
                ? {
                    template_id: judges.data?.items[0]?.id ?? "builtin:strict-correctness",
                    model: null,
                    strategy: "auto",
                  }
                : null,
            )
          }
        />
      </Form.Item>
      {judge ? (
        <Row gutter={16}>
          <Col xs={24} md={8}>
            <Form.Item label={t("templates:form.judgeTemplate")} htmlFor={`${idPrefix}-judge-tpl`}>
              <Select
                id={`${idPrefix}-judge-tpl`}
                value={judge.template_id}
                loading={judges.isLoading}
                options={(judges.data?.items ?? []).map((j) => ({ value: j.id, label: pickLocale(j.name) }))}
                onChange={(v: string) => setJudge({ ...judge, template_id: v })}
              />
            </Form.Item>
          </Col>
          <Col xs={24} md={10}>
            <Form.Item
              label={t("templates:form.judgeModel")}
              htmlFor={`${idPrefix}-judge-model`}
              help={
                !judge.model && tpl?.default_judge_model
                  ? t("templates:form.judgeModelDefault", { model: tpl.default_judge_model.model })
                  : undefined
              }
            >
              <ModelPicker
                id={`${idPrefix}-judge-model`}
                allowClear
                ariaLabel={t("templates:form.judgeModel")}
                value={judge.model}
                onChange={(m) => setJudge({ ...judge, model: m })}
              />
            </Form.Item>
          </Col>
          <Col xs={24} md={6}>
            <Form.Item label={t("templates:form.judgeStrategy")} htmlFor={`${idPrefix}-judge-strategy`}>
              <Select
                id={`${idPrefix}-judge-strategy`}
                value={judge.strategy}
                options={STRATEGIES.map((s) => ({ value: s, label: t(`templates:form.strategy.${s}`) }))}
                onChange={(v: JudgeStrategy) => setJudge({ ...judge, strategy: v })}
              />
            </Form.Item>
          </Col>
          <Col span={24}>
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              {t("templates:form.judgeNote")}
            </Typography.Text>
          </Col>
        </Row>
      ) : null}
    </>
  );
}
