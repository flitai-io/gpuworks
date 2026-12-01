import { Alert, Button, Checkbox, Drawer, Form, InputNumber, Radio, Select, Space } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { defaultToolMatch, type ToolMatchOptions } from "../../api/structured";
import { StructuredTryout } from "./StructuredTryout";

/** Tool-call settings of a tool_call benchmark: request tool_choice and how calls are matched (api.md §13). */
export function ToolMatchSettings({
  value,
  onChange,
  idPrefix,
  hideTryOut,
}: {
  value: ToolMatchOptions | null;
  onChange: (v: ToolMatchOptions) => void;
  idPrefix: string;
  /** the scoring page shows its own try-out next to the settings */
  hideTryOut?: boolean;
}) {
  const { t } = useTranslation();
  const o = { ...defaultToolMatch(), ...(value ?? {}) };
  const set = (patch: Partial<ToolMatchOptions>) => onChange({ ...o, ...patch });
  const [tryOpen, setTryOpen] = useState(false);
  return (
    <Form layout="vertical" component="div" data-testid={`${idPrefix}-tool-settings`}>
      {hideTryOut ? null : (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 16 }}
          message={t("structured:tool.engineTitle")}
          description={t("structured:tool.engineHelp")}
        />
      )}
      <Form.Item label={t("structured:tool.toolChoice")} help={t(`structured:tool.toolChoiceHelp.${o.tool_choice}`)}>
        <Radio.Group
          aria-label={t("structured:tool.toolChoice")}
          value={o.tool_choice}
          onChange={(e) => set({ tool_choice: e.target.value as ToolMatchOptions["tool_choice"] })}
          options={(["auto", "required", "none"] as const).map((v) => ({ value: v, label: v }))}
        />
      </Form.Item>
      <Form.Item label={t("structured:tool.arguments")}>
        <Radio.Group
          aria-label={t("structured:tool.arguments")}
          value={o.arguments}
          onChange={(e) => set({ arguments: e.target.value as ToolMatchOptions["arguments"] })}
          options={[
            { value: "loose", label: t("structured:tool.loose") },
            { value: "strict", label: t("structured:tool.strict") },
          ]}
        />
      </Form.Item>
      <Form.Item label={t("structured:tool.order")}>
        <Radio.Group
          aria-label={t("structured:tool.order")}
          value={o.order}
          onChange={(e) => set({ order: e.target.value as ToolMatchOptions["order"] })}
          options={[
            { value: "any", label: t("structured:tool.orderAny") },
            { value: "strict", label: t("structured:tool.orderStrict") },
          ]}
        />
      </Form.Item>
      <Form.Item
        label={t("structured:tool.ignore")}
        htmlFor={`${idPrefix}-ignore`}
        help={t("structured:tool.ignoreHelp")}
      >
        <Select
          id={`${idPrefix}-ignore`}
          mode="tags"
          value={o.ignore_fields}
          onChange={(v: string[]) => set({ ignore_fields: v })}
          placeholder="unit, options.verbose"
          style={{ maxWidth: 420, width: "100%" }}
          open={false}
        />
      </Form.Item>
      <Space wrap size={24}>
        <Form.Item label={t("structured:tool.tolerance")} htmlFor={`${idPrefix}-tolerance`}>
          <InputNumber
            id={`${idPrefix}-tolerance`}
            min={0}
            step={0.01}
            value={o.number_tolerance}
            onChange={(v) => set({ number_tolerance: v ?? 0 })}
          />
        </Form.Item>
        <Form.Item label={t("structured:tool.normalize")} htmlFor={`${idPrefix}-normalize`}>
          <Select
            id={`${idPrefix}-normalize`}
            value={o.string_normalize}
            style={{ width: 200 }}
            onChange={(v) => set({ string_normalize: v })}
            options={(["none", "trim", "trim_lower"] as const).map((n) => ({
              value: n,
              label: t(`structured:normalize.${n}`),
            }))}
          />
        </Form.Item>
      </Space>
      <Space direction="vertical" size={4}>
        <Checkbox checked={o.allow_extra_args} onChange={(e) => set({ allow_extra_args: e.target.checked })}>
          {t("structured:tool.allowExtraArgs")}
        </Checkbox>
        <Checkbox checked={o.allow_extra_calls} onChange={(e) => set({ allow_extra_calls: e.target.checked })}>
          {t("structured:tool.allowExtraCalls")}
        </Checkbox>
        <Checkbox checked={o.validate_schema} onChange={(e) => set({ validate_schema: e.target.checked })}>
          {t("structured:tool.validateSchema")}
        </Checkbox>
      </Space>
      {hideTryOut ? null : (
        <div>
          <Button style={{ marginTop: 12 }} onClick={() => setTryOpen(true)}>
            {t("structured:settings.tryOut")}
          </Button>
        </div>
      )}
      <Drawer
        open={tryOpen}
        onClose={() => setTryOpen(false)}
        width={760}
        title={t("structured:tool.tryOutTitle")}
        destroyOnClose
      >
        <StructuredTryout kind="tool_call" toolCall={o} />
      </Drawer>
    </Form>
  );
}
