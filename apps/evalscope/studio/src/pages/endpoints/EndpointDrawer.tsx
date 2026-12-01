import { MinusCircleOutlined, PlusOutlined } from "@ant-design/icons";
import { useQueryClient } from "@tanstack/react-query";
import { App, Alert, Button, Drawer, Form, Input, InputNumber, Radio, Space, Typography } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { createEndpoint, testEndpoint, testEndpointConfig, updateEndpoint } from "../../api/endpoints/library";
import { qk } from "../../api/hooks/queries";
import type { Endpoint, EndpointTestResult, KeyMode } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { useSaveWithConflict } from "../../components/revision";
import { EndpointTestPanel, type TestOptions } from "./EndpointTest";
import { ProxyFields } from "./ProxyFields";
import {
  BASE_URL_RE,
  initialValues,
  isForbiddenHeader,
  maskKey,
  toInput,
  type EndpointFormValues,
} from "./endpointForm";

const FORM_ID = "endpoint-drawer-form";
const KEY_MODES: KeyMode[] = ["saved", "none", "per_run"];

/** Create / edit an external endpoint (api.md §2). Mount it only while open. */
export function EndpointDrawer({
  endpoint,
  onClose,
  onSaved,
}: {
  endpoint: Endpoint | null;
  onClose: () => void;
  onSaved?: (ep: Endpoint) => void;
}) {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const qc = useQueryClient();
  const saveWithConflict = useSaveWithConflict();
  const [form] = Form.useForm<EndpointFormValues>();
  const [base, setBase] = useState<Endpoint | null>(endpoint);
  const [replacing, setReplacing] = useState(false);
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<unknown>(null);
  const [testedModels, setTestedModels] = useState<string[]>([]);
  const keyMode = Form.useWatch("key_mode", form) ?? base?.key_mode ?? "saved";

  const hasSavedKey = !!base?.has_api_key;
  // The key input shows for a new endpoint, when replacing, or when there is nothing stored yet.
  const showKeyInput = keyMode === "saved" && (!hasSavedKey || replacing);
  const clearsKey = keyMode !== "saved" && hasSavedKey;

  const invalidate = () => {
    void qc.invalidateQueries({ queryKey: qk.endpoints });
    void qc.invalidateQueries({ queryKey: qk.models });
  };

  async function onFinish(values: EndpointFormValues) {
    setSaving(true);
    setSaveError(null);
    try {
      const input = toInput(values, showKeyInput);
      let saved: Endpoint | null;
      if (base) {
        saved = await saveWithConflict<Endpoint, Endpoint>(
          (rev) => updateEndpoint(base.id, { ...input, revision: rev }),
          base.revision,
          {
            onReload: (cur) => {
              setBase(cur);
              form.setFieldsValue(initialValues(cur));
              setReplacing(false);
              setDirty(false);
            },
          },
        );
      } else {
        saved = await createEndpoint(input);
        message.success(t("common:save.saved"));
      }
      if (saved) {
        invalidate();
        onSaved?.(saved);
        onClose();
      }
    } catch (e) {
      setSaveError(e);
    } finally {
      setSaving(false);
    }
  }

  async function runTest(opts: TestOptions): Promise<EndpointTestResult> {
    const names: (string | number)[][] = [["base_url"], ["timeout"], ["headers"]];
    if (showKeyInput) names.push(["api_key"]);
    if (form.getFieldValue(["proxy", "url"]) !== undefined) names.push(["proxy", "url"]);
    await form.validateFields(names, { recursive: true });
    const values = { ...initialValues(base), ...form.getFieldsValue(true) } as EndpointFormValues;
    const body = { ...(opts.model ? { model: opts.model } : {}), ...(opts.chat ? { chat: true } : {}) };
    // Saved + untouched: test the saved endpoint. Otherwise test the form's config; for an edited
    // endpoint the server may use its stored key (endpoint_id; only towards the stored host).
    const result =
      base && !dirty
        ? await testEndpoint(base.id, body)
        : await testEndpointConfig({
            ...toInput(values, showKeyInput),
            ...(base ? { endpoint_id: base.id } : {}),
            ...body,
          });
    if (result.models.ok) setTestedModels(result.models.models);
    if (base && !dirty) invalidate();
    return result;
  }

  return (
    <Drawer
      open
      width={600}
      title={base ? t("endpoints:drawer.editTitle") : t("endpoints:drawer.newTitle")}
      onClose={onClose}
      maskClosable={!dirty}
      footer={
        <Space style={{ display: "flex", justifyContent: "flex-end" }}>
          <Button onClick={onClose}>{t("common:action.cancel")}</Button>
          <Button type="primary" htmlType="submit" form={FORM_ID} loading={saving}>
            {t("common:action.save")}
          </Button>
        </Space>
      }
    >
      <Form<EndpointFormValues>
        id={FORM_ID}
        form={form}
        layout="vertical"
        requiredMark="optional"
        initialValues={initialValues(endpoint)}
        onFinish={(v) => void onFinish(v)}
        onValuesChange={() => setDirty(true)}
      >
        {saveError ? <ErrorAlert error={saveError} compact /> : null}
        <Form.Item
          name="name"
          label={t("endpoints:form.name")}
          rules={[{ required: true, whitespace: true, message: t("endpoints:form.nameRequired") }]}
        >
          <Input autoFocus maxLength={64} />
        </Form.Item>
        <Form.Item
          name="base_url"
          label={t("endpoints:form.baseUrl")}
          extra={t("endpoints:form.baseUrlHelp")}
          rules={[
            { required: true, message: t("endpoints:form.baseUrlRequired") },
            { pattern: BASE_URL_RE, message: t("endpoints:form.baseUrlInvalid") },
          ]}
        >
          <Input placeholder="https://api.openai.com/v1" />
        </Form.Item>
        <Form.Item name="key_mode" label={t("endpoints:form.keyMode")}>
          <Radio.Group>
            <Space direction="vertical" size={6}>
              {KEY_MODES.map((m) => (
                <div key={m}>
                  <Radio value={m}>{t(`endpoints:keyMode.${m}`)}</Radio>
                  <div style={{ marginInlineStart: 24 }}>
                    <Typography.Text type="secondary">{t(`endpoints:keyModeHelp.${m}`)}</Typography.Text>
                  </div>
                </div>
              ))}
            </Space>
          </Radio.Group>
        </Form.Item>
        {clearsKey ? (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 16 }}
            message={t("endpoints:form.clearKeyWarning", { key: maskKey(base?.api_key_last4) })}
          />
        ) : null}
        {keyMode === "saved" && hasSavedKey && !replacing ? (
          <Form.Item label={t("endpoints:form.apiKey")}>
            <Space>
              <Typography.Text>{t("endpoints:form.keySaved", { key: maskKey(base?.api_key_last4) })}</Typography.Text>
              <Button size="small" onClick={() => setReplacing(true)}>
                {t("endpoints:form.replaceKey")}
              </Button>
            </Space>
          </Form.Item>
        ) : null}
        {showKeyInput ? (
          <Form.Item
            name="api_key"
            label={t("endpoints:form.apiKey")}
            rules={[{ required: true, message: t("endpoints:form.apiKeyRequired") }]}
            extra={t("endpoints:form.apiKeyHelp")}
          >
            <Input.Password autoComplete="new-password" placeholder="sk-…" />
          </Form.Item>
        ) : null}
        {keyMode === "saved" && hasSavedKey && replacing ? (
          <Button
            size="small"
            type="link"
            style={{ padding: 0, marginBottom: 16 }}
            onClick={() => {
              setReplacing(false);
              form.setFieldValue("api_key", "");
            }}
          >
            {t("endpoints:form.cancelReplace")}
          </Button>
        ) : null}
        <Form.Item label={t("endpoints:form.headers")} extra={t("endpoints:form.headersHelp")}>
          <Form.List name="headers">
            {(fields, { add, remove }) => (
              <Space direction="vertical" size={8} style={{ width: "100%" }}>
                {fields.map((f, i) => (
                  <Space key={f.key} align="start" style={{ display: "flex" }}>
                    <Form.Item
                      name={[f.name, "name"]}
                      style={{ marginBottom: 0 }}
                      rules={[
                        { required: true, whitespace: true, message: t("endpoints:form.headerNameRequired") },
                        {
                          validator: (_r, v?: string) =>
                            isForbiddenHeader(v)
                              ? Promise.reject(new Error(t("errors:endpoint.header_forbidden")))
                              : Promise.resolve(),
                        },
                      ]}
                    >
                      <Input aria-label={t("endpoints:form.headerName", { n: i + 1 })} placeholder="X-Header" />
                    </Form.Item>
                    <Form.Item name={[f.name, "value"]} style={{ marginBottom: 0 }}>
                      <Input aria-label={t("endpoints:form.headerValue", { n: i + 1 })} placeholder="value" />
                    </Form.Item>
                    <Button
                      type="text"
                      aria-label={t("endpoints:form.removeHeader", { n: i + 1 })}
                      icon={<MinusCircleOutlined aria-hidden />}
                      onClick={() => {
                        remove(f.name);
                        setDirty(true);
                      }}
                    />
                  </Space>
                ))}
                <Button
                  type="dashed"
                  icon={<PlusOutlined aria-hidden />}
                  onClick={() => {
                    add({ name: "", value: "" });
                    setDirty(true);
                  }}
                >
                  {t("endpoints:form.addHeader")}
                </Button>
              </Space>
            )}
          </Form.List>
        </Form.Item>
        <ProxyFields form={form} saved={base?.proxy} />
        <Form.Item
          name="timeout"
          label={t("endpoints:form.timeout")}
          rules={[{ required: true, type: "number", min: 1, max: 3600, message: t("endpoints:form.timeoutInvalid") }]}
        >
          <InputNumber min={1} max={3600} style={{ width: 180 }} />
        </Form.Item>
      </Form>

      <Typography.Title level={5} style={{ marginTop: 24 }}>
        {t("endpoints:test.title")}
      </Typography.Title>
      <EndpointTestPanel
        run={runTest}
        modelHints={testedModels.length ? testedModels : (base?.models_cache?.models ?? [])}
      />
    </Drawer>
  );
}
