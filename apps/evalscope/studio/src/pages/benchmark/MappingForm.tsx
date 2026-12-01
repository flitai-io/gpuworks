import { Alert, Input, Radio, Space, Typography } from "antd";
import { useId, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { BenchmarkKind, ErrorDetail } from "../../api/types";
import { ColumnMultiSelect, ColumnSelect, Field, TemplateInput } from "./fields";
import type { AnswerFormat, EditorForm } from "./model";
import { ToolCallMapping, ToolCallSourceField } from "./ToolCallMapping";

type Props = {
  form: EditorForm;
  columns: string[];
  /** Column list comes from an upload (otherwise names may be typed freely). */
  known: boolean;
  serverErrors: ErrorDetail[];
  onChange: (patch: Partial<EditorForm>) => void;
  onKind: (kind: BenchmarkKind) => void;
};

function Choice<T extends string>({
  value,
  onChange,
  options,
  label,
}: {
  value: T;
  onChange: (v: T) => void;
  options: { value: T; label: ReactNode }[];
  label: string;
}) {
  const name = useId();
  return (
    <div role="radiogroup" aria-label={label}>
      <Radio.Group name={name} value={value} onChange={(e) => onChange(e.target.value as T)} options={options} />
    </div>
  );
}

export function MappingForm({ form, columns, known, serverErrors, onChange, onKind }: Props) {
  const { t } = useTranslation();
  const free = !known;
  const errFor = (slot: string) => serverErrors.find((e) => e.path?.startsWith(`mapping.${slot}`))?.message;
  const col = (id: string, ariaLabel: string) => ({ id, columns, free, ariaLabel });

  return (
    <div>
      <Field label={t("benchmark:mapping.kind.label")} required>
        <Choice<BenchmarkKind>
          label={t("benchmark:mapping.kind.label")}
          value={form.kind}
          onChange={onKind}
          options={[
            { value: "qa", label: t("benchmark:mapping.kind.qa") },
            { value: "mcq", label: t("benchmark:mapping.kind.mcq") },
            { value: "tool_call", label: t("structured:kind.tool_call") },
          ]}
        />
        <Typography.Paragraph type="secondary" style={{ margin: "6px 0 0", fontSize: 12 }}>
          {form.kind === "qa"
            ? t("benchmark:mapping.kind.qaHelp")
            : form.kind === "mcq"
              ? t("benchmark:mapping.kind.mcqHelp")
              : t("structured:kind.toolCallHelp")}
        </Typography.Paragraph>
      </Field>

      {form.kind === "tool_call" ? <ToolCallSourceField form={form} onChange={onChange} /> : null}
      {form.kind === "tool_call" && form.toolInput === "messages" ? null : (
        <Field label={t("benchmark:mapping.input.label")} htmlFor="map-input" required error={errFor("input")}>
          <Space direction="vertical" size={8} style={{ width: "100%" }}>
            <Choice<EditorForm["inputMode"]>
              label={t("benchmark:mapping.input.mode")}
              value={form.inputMode}
              onChange={(v) => onChange({ inputMode: v })}
              options={[
                { value: "field", label: t("benchmark:mapping.input.field") },
                { value: "template", label: t("benchmark:mapping.input.template") },
              ]}
            />
            {form.inputMode === "field" ? (
              <ColumnSelect
                {...col("map-input", t("benchmark:mapping.input.fieldAria"))}
                placeholder={t("benchmark:mapping.pickColumn")}
                value={form.inputField}
                onChange={(v) => onChange({ inputField: v })}
                status={errFor("input") ? "error" : undefined}
              />
            ) : (
              <>
                <TemplateInput
                  id="map-input"
                  ariaLabel={t("benchmark:mapping.input.templateAria")}
                  value={form.inputTemplate}
                  onChange={(v) => onChange({ inputTemplate: v })}
                  columns={columns}
                  status={errFor("input") ? "error" : undefined}
                />
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  {t("benchmark:mapping.input.templateHelp")}
                </Typography.Text>
              </>
            )}
          </Space>
        </Field>
      )}

      {form.kind === "tool_call" ? (
        <ToolCallMapping form={form} columns={columns} free={free} errFor={errFor} onChange={onChange} />
      ) : form.kind === "qa" ? (
        <Field label={t("benchmark:mapping.reference.label")} htmlFor="map-reference" error={errFor("reference")}>
          <ColumnSelect
            {...col("map-reference", t("benchmark:mapping.reference.label"))}
            allowClear
            placeholder={t("benchmark:mapping.reference.none")}
            value={form.reference}
            onChange={(v) => onChange({ reference: v })}
          />
          {!form.reference ? (
            <Alert style={{ marginTop: 8 }} type="info" showIcon message={t("benchmark:mapping.reference.noneHint")} />
          ) : null}
        </Field>
      ) : (
        <>
          <Field label={t("benchmark:mapping.choices.label")} htmlFor="map-choices" required error={errFor("choices")}>
            <Space direction="vertical" size={8} style={{ width: "100%" }}>
              <Choice<EditorForm["choicesMode"]>
                label={t("benchmark:mapping.choices.mode")}
                value={form.choicesMode}
                onChange={(v) => onChange({ choicesMode: v })}
                options={[
                  { value: "fields", label: t("benchmark:mapping.choices.fields") },
                  { value: "field", label: t("benchmark:mapping.choices.field") },
                ]}
              />
              {form.choicesMode === "fields" ? (
                <ColumnMultiSelect
                  {...col("map-choices", t("benchmark:mapping.choices.fieldsAria"))}
                  placeholder={t("benchmark:mapping.choices.fieldsPlaceholder")}
                  value={form.choicesFields}
                  onChange={(v) => onChange({ choicesFields: v })}
                  status={errFor("choices") ? "error" : undefined}
                />
              ) : (
                <ColumnSelect
                  {...col("map-choices", t("benchmark:mapping.choices.fieldAria"))}
                  placeholder={t("benchmark:mapping.pickColumn")}
                  value={form.choicesField}
                  onChange={(v) => onChange({ choicesField: v })}
                  status={errFor("choices") ? "error" : undefined}
                />
              )}
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {form.choicesMode === "fields"
                  ? t("benchmark:mapping.choices.fieldsHelp")
                  : t("benchmark:mapping.choices.fieldHelp")}
              </Typography.Text>
            </Space>
          </Field>
          <Field label={t("benchmark:mapping.answer.label")} htmlFor="map-answer" required error={errFor("answer")}>
            <Space direction="vertical" size={8} style={{ width: "100%" }}>
              <ColumnSelect
                {...col("map-answer", t("benchmark:mapping.answer.label"))}
                placeholder={t("benchmark:mapping.pickColumn")}
                value={form.answerField}
                onChange={(v) => onChange({ answerField: v })}
                status={errFor("answer") ? "error" : undefined}
              />
              <Choice<AnswerFormat>
                label={t("benchmark:mapping.answer.format")}
                value={form.answerFormat}
                onChange={(v) => onChange({ answerFormat: v })}
                options={[
                  { value: "letter", label: t("benchmark:mapping.answer.letter") },
                  { value: "index", label: t("benchmark:mapping.answer.index") },
                  { value: "text", label: t("benchmark:mapping.answer.text") },
                ]}
              />
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {t(`benchmark:mapping.answer.${form.answerFormat}Help`)}
              </Typography.Text>
            </Space>
          </Field>
        </>
      )}

      <Field label={t("benchmark:mapping.system.label")} htmlFor="map-system" error={errFor("system")}>
        <Space direction="vertical" size={8} style={{ width: "100%" }}>
          <Choice<EditorForm["systemMode"]>
            label={t("benchmark:mapping.system.mode")}
            value={form.systemMode}
            onChange={(v) => onChange({ systemMode: v })}
            options={[
              { value: "none", label: t("benchmark:mapping.system.none") },
              { value: "field", label: t("benchmark:mapping.system.field") },
              { value: "value", label: t("benchmark:mapping.system.value") },
            ]}
          />
          {form.systemMode === "field" ? (
            <ColumnSelect
              {...col("map-system", t("benchmark:mapping.system.fieldAria"))}
              placeholder={t("benchmark:mapping.pickColumn")}
              value={form.systemField}
              onChange={(v) => onChange({ systemField: v })}
            />
          ) : null}
          {form.systemMode === "value" ? (
            <Input.TextArea
              id="map-system"
              aria-label={t("benchmark:mapping.system.valueAria")}
              rows={2}
              value={form.systemValue}
              onChange={(e) => onChange({ systemValue: e.target.value })}
            />
          ) : null}
        </Space>
      </Field>

      <div style={{ display: "grid", gap: "0 16px", gridTemplateColumns: "repeat(auto-fit, minmax(180px, 1fr))" }}>
        <Field
          label={t("benchmark:mapping.subset.label")}
          htmlFor="map-subset"
          error={errFor("subset")}
          extra={t("benchmark:mapping.subset.help")}
        >
          <ColumnSelect
            {...col("map-subset", t("benchmark:mapping.subset.label"))}
            allowClear
            placeholder={t("benchmark:mapping.subset.none")}
            value={form.subsetField}
            onChange={(v) => onChange({ subsetField: v })}
          />
        </Field>
        <Field label={t("benchmark:mapping.id.label")} htmlFor="map-id" error={errFor("id")}>
          <ColumnSelect
            {...col("map-id", t("benchmark:mapping.id.label"))}
            allowClear
            placeholder={t("benchmark:mapping.id.none")}
            value={form.idField}
            onChange={(v) => onChange({ idField: v })}
          />
        </Field>
      </div>

      <Field label={t("benchmark:mapping.keep.label")} htmlFor="map-keep" extra={t("benchmark:mapping.keep.help")}>
        <ColumnMultiSelect
          {...col("map-keep", t("benchmark:mapping.keep.label"))}
          placeholder={t("benchmark:mapping.keep.all")}
          value={form.keepFields}
          onChange={(v) => onChange({ keepFields: v })}
        />
      </Field>
    </div>
  );
}
