import { Card, Form, Input, Space } from "antd";
import { useTranslation } from "react-i18next";
import type { SpecParams, StudioTaskSpec } from "../../api/types";
import { ModelPicker } from "../pickers";
import { BenchmarksSection } from "./BenchmarksSection";
import { JudgeSection } from "./JudgeSection";
import { ParamsSection } from "./ParamsSection";

/**
 * The full StudioTaskSpec form, shared by the wizard's advanced settings and
 * the template editor. Controlled: every change produces a new spec.
 */
export function TaskSpecForm({
  spec,
  onChange,
  hideModel,
  hideBenchmarks,
  overridden,
  onRevertOverride,
  idPrefix = "spec",
}: {
  spec: StudioTaskSpec;
  onChange: (s: StudioTaskSpec) => void;
  hideModel?: boolean;
  hideBenchmarks?: boolean;
  overridden?: Set<keyof SpecParams>;
  onRevertOverride?: (path: string) => void;
  idPrefix?: string;
}) {
  const { t } = useTranslation();
  return (
    <Form layout="vertical" component="div">
      <Space direction="vertical" size={16} style={{ width: "100%" }}>
        <Card size="small" title={t("templates:form.basics")}>
          <Form.Item label={t("templates:form.name")} htmlFor={`${idPrefix}-name`}>
            <Input
              id={`${idPrefix}-name`}
              value={spec.name}
              placeholder={t("templates:form.namePlaceholder")}
              onChange={(e) => onChange({ ...spec, name: e.target.value })}
            />
          </Form.Item>
          {hideModel ? null : (
            <Form.Item label={t("templates:form.model")} htmlFor={`${idPrefix}-model`} required>
              <ModelPicker
                id={`${idPrefix}-model`}
                ariaLabel={t("templates:form.model")}
                value={spec.model}
                onChange={(m) => onChange({ ...spec, model: m })}
              />
            </Form.Item>
          )}
        </Card>
        {hideBenchmarks ? null : (
          <Card size="small" title={t("templates:form.benchmarksTitle")}>
            <BenchmarksSection spec={spec} onChange={onChange} idPrefix={idPrefix} />
          </Card>
        )}
        <Card size="small" title={t("templates:form.paramsTitle")}>
          <ParamsSection
            params={spec.params}
            onChange={(params) => onChange({ ...spec, params })}
            overridden={overridden}
            onRevertOverride={onRevertOverride}
            idPrefix={idPrefix}
          />
        </Card>
        <Card size="small" title={t("templates:form.judgeTitle")}>
          <JudgeSection spec={spec} onChange={onChange} idPrefix={idPrefix} />
        </Card>
      </Space>
    </Form>
  );
}
