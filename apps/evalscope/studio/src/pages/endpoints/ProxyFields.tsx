import { Button, Form, Input, Radio, Space, Typography } from "antd";
import type { FormInstance } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useInfo } from "../../api/hooks/queries";
import type { NodeProxy, ProxyMode, ProxyRoute, ProxySetting } from "../../api/types";
import { PROXY_MODES, PROXY_URL_RE } from "./proxyForm";

/** One line saying where requests go: "Custom proxy http://***:***@p:3128", "Direct (matches NO_PROXY)"… */
export function ProxyRouteText({ route, type }: { route: ProxyRoute; type?: "secondary" }) {
  const { t } = useTranslation();
  return (
    <Typography.Text type={type} data-route={route.reason}>
      {t(`proxy:route.${route.reason}`, { proxy: route.proxy ?? "", env: route.env_var ?? "" })}
    </Typography.Text>
  );
}

/** The node's proxy variables as the container sees them (credentials masked by the server). */
export function NodeProxySummary({ node }: { node: NodeProxy | undefined }) {
  const { t } = useTranslation();
  if (!node) return null;
  const vars = (["https", "http", "all"] as const).flatMap((k) => (node[k] ? [node[k]!] : []));
  if (!vars.length) return <Typography.Text type="secondary">{t("proxy:node.none")}</Typography.Text>;
  return (
    <Typography.Text type="secondary" aria-label={t("proxy:node.current")}>
      {t("proxy:node.current")}
      {vars.map((v) => `${v.env_var}=${v.url}`).join("；")}
      {node.no_proxy ? ` · ${t("proxy:node.noProxy", { value: node.no_proxy })}` : null}
    </Typography.Text>
  );
}

/**
 * The proxy fields of the endpoint form, under `proxy.*`. A stored custom URL is shown masked with
 * "Replace" (like the API key): leaving it alone keeps it and its credentials on the server.
 */
export function ProxyFields({ form, saved }: { form: FormInstance; saved: ProxySetting | null | undefined }) {
  const { t } = useTranslation();
  const info = useInfo();
  const mode: ProxyMode = Form.useWatch(["proxy", "mode"], form) ?? saved?.mode ?? "node";
  const [replacing, setReplacing] = useState(false);
  const hasSavedUrl = saved?.mode === "custom" && !!saved.url;
  const showUrlInput = mode === "custom" && (!hasSavedUrl || replacing);

  return (
    <Form.Item label={t("proxy:label")} extra={t("proxy:scope")} style={{ marginBottom: 16 }}>
      <Form.Item name={["proxy", "mode"]} noStyle>
        <Radio.Group aria-label={t("proxy:label")}>
          <Space direction="vertical" size={6}>
            {PROXY_MODES.map((m) => (
              <div key={m}>
                <Radio value={m}>{t(`proxy:mode.${m}`)}</Radio>
                <div style={{ marginInlineStart: 24 }}>
                  <Typography.Text type="secondary">{t(`proxy:modeHelp.${m}`)}</Typography.Text>
                  {m === "node" && mode === "node" ? (
                    <div>
                      <NodeProxySummary node={info.data?.node_proxy} />
                    </div>
                  ) : null}
                </div>
              </div>
            ))}
          </Space>
        </Radio.Group>
      </Form.Item>
      {mode === "custom" && hasSavedUrl && !replacing ? (
        <div style={{ marginTop: 12 }}>
          <Space wrap>
            <Typography.Text>{t("proxy:urlSaved", { url: saved?.url ?? "" })}</Typography.Text>
            <Button size="small" onClick={() => setReplacing(true)}>
              {t("proxy:replaceUrl")}
            </Button>
          </Space>
        </div>
      ) : null}
      {showUrlInput ? (
        <Form.Item
          name={["proxy", "url"]}
          label={t("proxy:url")}
          extra={t("proxy:urlHelp")}
          style={{ marginTop: 12, marginBottom: 0 }}
          rules={[
            { required: true, whitespace: true, message: t("proxy:urlRequired") },
            { pattern: PROXY_URL_RE, message: t("proxy:urlInvalid") },
          ]}
        >
          <Input autoComplete="off" placeholder="http://proxy.example.com:3128" />
        </Form.Item>
      ) : null}
      {mode === "custom" && hasSavedUrl && replacing ? (
        <Button
          size="small"
          type="link"
          style={{ padding: 0 }}
          onClick={() => {
            setReplacing(false);
            form.setFieldValue(["proxy", "url"], "");
          }}
        >
          {t("proxy:cancelReplace")}
        </Button>
      ) : null}
      {mode !== "direct" ? (
        <Form.Item
          name={["proxy", "no_proxy"]}
          label={t("proxy:noProxy")}
          extra={t("proxy:noProxyHelp")}
          style={{ marginTop: 12, marginBottom: 0 }}
        >
          <Input placeholder=".internal.example.com,10.0.0.0/8" />
        </Form.Item>
      ) : null}
    </Form.Item>
  );
}
