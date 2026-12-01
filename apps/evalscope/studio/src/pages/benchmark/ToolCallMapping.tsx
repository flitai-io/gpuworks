import { Radio, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { ColumnSelect, Field } from "./fields";
import type { EditorForm } from "./model";

/** Field slots of a tool_call benchmark: messages (or the question slot), tools, expected calls, should-call. */
export function ToolCallSourceField({
  form,
  onChange,
}: {
  form: EditorForm;
  onChange: (patch: Partial<EditorForm>) => void;
}) {
  const { t } = useTranslation();
  return (
    <Field label={t("structured:mapping.source")}>
      <Radio.Group
        aria-label={t("structured:mapping.source")}
        value={form.toolInput}
        onChange={(e) => onChange({ toolInput: e.target.value as EditorForm["toolInput"] })}
        options={[
          { value: "question", label: t("structured:mapping.sourceQuestion") },
          { value: "messages", label: t("structured:mapping.sourceMessages") },
        ]}
      />
    </Field>
  );
}

export function ToolCallMapping({
  form,
  columns,
  free,
  errFor,
  onChange,
}: {
  form: EditorForm;
  columns: string[];
  free: boolean;
  errFor: (slot: string) => string | undefined;
  onChange: (patch: Partial<EditorForm>) => void;
}) {
  const { t } = useTranslation();
  const col = (id: string, ariaLabel: string) => ({ id, columns, free, ariaLabel });
  return (
    <>
      {form.toolInput === "messages" ? (
        <Field
          label={t("structured:mapping.messages")}
          htmlFor="map-messages"
          required
          error={errFor("messages")}
          extra={t("structured:mapping.messagesHelp")}
        >
          <ColumnSelect
            {...col("map-messages", t("structured:mapping.messages"))}
            placeholder={t("benchmark:mapping.pickColumn")}
            value={form.messagesField}
            onChange={(v) => onChange({ messagesField: v })}
            status={errFor("messages") ? "error" : undefined}
          />
        </Field>
      ) : null}
      <Field
        label={t("structured:mapping.tools")}
        htmlFor="map-tools"
        required
        error={errFor("tools")}
        extra={t("structured:mapping.toolsHelp")}
      >
        <ColumnSelect
          {...col("map-tools", t("structured:mapping.tools"))}
          placeholder={t("benchmark:mapping.pickColumn")}
          value={form.toolsField}
          onChange={(v) => onChange({ toolsField: v })}
          status={errFor("tools") ? "error" : undefined}
        />
      </Field>
      <Field
        label={t("structured:mapping.toolCalls")}
        htmlFor="map-tool-calls"
        error={errFor("tool_calls")}
        extra={t("structured:mapping.toolCallsHelp")}
      >
        <ColumnSelect
          {...col("map-tool-calls", t("structured:mapping.toolCalls"))}
          allowClear
          placeholder={t("benchmark:mapping.pickColumn")}
          value={form.toolCallsField}
          onChange={(v) => onChange({ toolCallsField: v })}
        />
      </Field>
      <Field
        label={t("structured:mapping.shouldCall")}
        htmlFor="map-should-call"
        error={errFor("should_call")}
        extra={t("structured:mapping.shouldCallHelp")}
      >
        <ColumnSelect
          {...col("map-should-call", t("structured:mapping.shouldCall"))}
          allowClear
          placeholder={t("structured:mapping.shouldCallNone")}
          value={form.shouldCallField}
          onChange={(v) => onChange({ shouldCallField: v })}
        />
      </Field>
      <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginTop: -8 }}>
        {t("structured:mapping.formatHelp")}
      </Typography.Paragraph>
    </>
  );
}
