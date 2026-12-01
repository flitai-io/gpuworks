import { Form, Input, Modal, Typography } from "antd";
import { useCallback, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useEndpoints } from "../api/hooks/queries";

type Pending = { ids: string[]; resolve: (keys: Record<string, string> | null) => void };

/**
 * Asks for the keys of `key_mode=per_run` endpoints. Keys stay in memory for
 * this one request (api.md §8.1) and are never persisted by the UI.
 */
export function useApiKeyPrompt(): [ReactNode, (ids: string[]) => Promise<Record<string, string> | null>] {
  const { t } = useTranslation();
  const endpoints = useEndpoints();
  const [pending, setPending] = useState<Pending | null>(null);
  const [form] = Form.useForm<Record<string, string>>();
  const ref = useRef<Pending | null>(null);

  const ask = useCallback(
    (ids: string[]) =>
      new Promise<Record<string, string> | null>((resolve) => {
        if (!ids.length) return resolve({});
        form.resetFields();
        const p = { ids, resolve };
        ref.current = p;
        setPending(p);
      }),
    [form],
  );

  const close = (keys: Record<string, string> | null) => {
    ref.current?.resolve(keys);
    ref.current = null;
    setPending(null);
  };

  const node = (
    <Modal
      open={!!pending}
      title={t("common:apiKey.title")}
      okText={t("common:action.continue")}
      cancelText={t("common:action.cancel")}
      onCancel={() => close(null)}
      onOk={() => form.submit()}
      forceRender
    >
      <Typography.Paragraph type="secondary">{t("common:apiKey.help")}</Typography.Paragraph>
      <Form form={form} layout="vertical" onFinish={(v) => close(v)}>
        {pending?.ids.map((id, i) => {
          const ep = endpoints.data?.items.find((e) => e.id === id);
          return (
            <Form.Item
              key={id}
              name={id}
              label={t("common:apiKey.label", { name: ep?.name ?? id })}
              rules={[{ required: true, message: t("common:apiKey.required") }]}
            >
              <Input.Password
                autoFocus={i === 0}
                autoComplete="off"
                placeholder="sk-…"
                onPressEnter={() => form.submit()}
              />
            </Form.Item>
          );
        })}
      </Form>
    </Modal>
  );
  return [node, ask];
}
