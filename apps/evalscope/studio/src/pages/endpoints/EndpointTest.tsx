import { CheckCircleFilled, CloseCircleFilled } from "@ant-design/icons";
import { Alert, AutoComplete, Button, Checkbox, Space, Tag, Typography } from "antd";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { EndpointTestResult, InlineError } from "../../api/types";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { colors } from "../../theme";
import { ProxyRouteText } from "./ProxyFields";

export type TestOptions = { model?: string; chat?: boolean };

const MAX_MODEL_TAGS = 30;

function Section({
  title,
  ok,
  status,
  latency,
  error,
  children,
}: {
  title: string;
  ok: boolean;
  status: number | null;
  latency: number | null;
  error: InlineError | null;
  children?: React.ReactNode;
}) {
  const { t } = useTranslation();
  return (
    <div role="group" aria-label={title} style={{ padding: "8px 0", borderTop: `1px solid ${colors.borderSoft}` }}>
      <Space wrap size={8}>
        {ok ? (
          <CheckCircleFilled style={{ color: colors.success }} aria-hidden />
        ) : (
          <CloseCircleFilled style={{ color: colors.danger }} aria-hidden />
        )}
        <Typography.Text strong>{title}</Typography.Text>
        <Typography.Text type={ok ? "success" : "danger"}>
          {ok ? t("endpoints:test.ok") : t("endpoints:test.failed")}
        </Typography.Text>
        {status != null ? <Tag>{t("endpoints:test.status", { status })}</Tag> : null}
        {latency != null ? <Tag>{t("endpoints:test.latency", { ms: latency })}</Tag> : null}
      </Space>
      {error ? (
        <div style={{ marginTop: 4 }}>
          <Typography.Text type="danger">{errorText(error)}</Typography.Text>
        </div>
      ) : null}
      {children}
    </div>
  );
}

export function TestResultView({ result, chatRequested }: { result: EndpointTestResult; chatRequested: boolean }) {
  const { t } = useTranslation();
  const models = result.models.models;
  return (
    <div aria-live="polite">
      {result.route ? (
        <div role="group" aria-label={t("proxy:routeLabel")} style={{ padding: "4px 0" }}>
          <Typography.Text type="secondary">{t("proxy:routeLabel")}：</Typography.Text>
          <ProxyRouteText route={result.route} />
        </div>
      ) : null}
      <Section
        title={t("endpoints:test.modelsSection")}
        ok={result.models.ok}
        status={result.models.status}
        latency={result.models.latency_ms}
        error={result.models.error}
      >
        {result.models.ok ? (
          <div style={{ marginTop: 6 }}>
            <Typography.Text type="secondary">
              {t("endpoints:test.modelCount", { count: models.length })}
            </Typography.Text>
            <div style={{ marginTop: 4, display: "flex", flexWrap: "wrap", gap: 4 }}>
              {models.slice(0, MAX_MODEL_TAGS).map((m) => (
                <Tag key={m} style={{ margin: 0 }}>
                  {m}
                </Tag>
              ))}
              {models.length > MAX_MODEL_TAGS ? (
                <Typography.Text type="secondary">
                  {t("endpoints:test.moreModels", { count: models.length - MAX_MODEL_TAGS })}
                </Typography.Text>
              ) : null}
            </div>
          </div>
        ) : null}
      </Section>
      {result.chat ? (
        <Section
          title={t("endpoints:test.chatSection")}
          ok={result.chat.ok}
          status={result.chat.status}
          latency={result.chat.latency_ms}
          error={result.chat.error}
        >
          {result.chat.model ? (
            <div style={{ marginTop: 6 }}>
              <Tag style={{ margin: 0 }}>{result.chat.model}</Tag>
            </div>
          ) : null}
        </Section>
      ) : chatRequested ? (
        <div role="group" aria-label={t("endpoints:test.chatSection")} style={{ padding: "8px 0" }}>
          <Typography.Text type="secondary">{t("endpoints:test.chatSkipped")}</Typography.Text>
        </div>
      ) : null}
    </div>
  );
}

/**
 * "Test connection" block shared by the drawer (saved or unsaved config) and the
 * table's quick test modal. `run` performs the request; validation errors it
 * throws are the caller's to show (the drawer shows them on the form fields).
 */
export function EndpointTestPanel({
  run,
  modelHints,
  blocked,
  autoRun,
  onDone,
}: {
  run: (opts: TestOptions) => Promise<EndpointTestResult>;
  modelHints?: string[];
  blocked?: string | null;
  autoRun?: boolean;
  onDone?: (r: EndpointTestResult) => void;
}) {
  const { t } = useTranslation();
  const [model, setModel] = useState("");
  const [chat, setChat] = useState(false);
  const [loading, setLoading] = useState(false);
  const [result, setResult] = useState<{ value: EndpointTestResult; chat: boolean } | null>(null);
  const [error, setError] = useState<unknown>(null);
  const seq = useRef(0);
  const autoStarted = useRef(false);

  async function go() {
    const mine = ++seq.current;
    setLoading(true);
    setError(null);
    try {
      const opts: TestOptions = {};
      if (model.trim()) opts.model = model.trim();
      if (chat) opts.chat = true;
      const value = await run(opts);
      if (mine !== seq.current) return;
      setResult({ value, chat });
      onDone?.(value);
    } catch (e) {
      if (mine !== seq.current) return;
      // Form validation rejections carry `errorFields`; the form already shows them.
      if (e && typeof e === "object" && "errorFields" in e) setResult(null);
      else {
        setResult(null);
        setError(e);
      }
    } finally {
      if (mine === seq.current) setLoading(false);
    }
  }

  const goRef = useRef(go);
  goRef.current = go;
  useEffect(() => {
    if (autoRun && !autoStarted.current) {
      autoStarted.current = true;
      void goRef.current();
    }
  }, [autoRun]);

  const options = (modelHints ?? []).map((m) => ({ value: m }));
  return (
    <div>
      <Space direction="vertical" size={8} style={{ width: "100%" }}>
        <Space wrap size={12} align="center">
          <AutoComplete
            aria-label={t("endpoints:test.modelLabel")}
            placeholder={t("endpoints:test.modelPlaceholder")}
            value={model}
            options={options}
            onChange={setModel}
            filterOption={(input, opt) => (opt?.value ?? "").toLowerCase().includes(input.toLowerCase())}
            style={{ width: 260 }}
          />
          <Checkbox checked={chat} onChange={(e) => setChat(e.target.checked)}>
            {t("endpoints:test.chatLabel")}
          </Checkbox>
          <Button onClick={() => void go()} loading={loading} disabled={!!blocked}>
            {t("endpoints:test.run")}
          </Button>
        </Space>
        {blocked ? <Alert type="info" showIcon message={blocked} /> : null}
        {error ? <ErrorAlert error={error} compact /> : null}
        {result ? <TestResultView result={result.value} chatRequested={result.chat} /> : null}
      </Space>
    </div>
  );
}
