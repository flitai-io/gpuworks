import { Alert, Card, Space, Tag, Typography } from "antd";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { validateYaml } from "../../api/endpoints/library";
import type { InlineError, StudioTaskSpec } from "../../api/types";
import { CodeEditor, type EditorMarker } from "../../components/CodeEditor";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { overridePaths } from "../../utils/spec";

export const YAML_DEBOUNCE_MS = 800;

/**
 * Expert YAML view of the compiled TaskConfig. Form → YAML: the compiled text
 * replaces the editor content unless the user is editing it. YAML → form:
 * debounced /validate-yaml turns the edit into `task_config_overrides`;
 * syntax errors stay on this side and never touch the form (ui-pages §3.11).
 */
export function YamlPane({
  spec,
  compiledYaml,
  onOverrides,
}: {
  spec: StudioTaskSpec;
  compiledYaml: string | undefined;
  onOverrides: (o: Record<string, unknown>) => void;
}) {
  const { t } = useTranslation();
  const [text, setText] = useState(compiledYaml ?? "");
  const [dirty, setDirty] = useState(false);
  const [focused, setFocused] = useState(false);
  const [errors, setErrors] = useState<InlineError[]>([]);
  const [reqError, setReqError] = useState<unknown>(null);
  const [checking, setChecking] = useState(false);
  const specRef = useRef(spec);
  specRef.current = spec;

  useEffect(() => {
    if (compiledYaml !== undefined && !dirty && !focused) setText(compiledYaml);
  }, [compiledYaml, dirty, focused]);

  useEffect(() => {
    if (!dirty) return;
    const id = setTimeout(async () => {
      setChecking(true);
      setReqError(null);
      try {
        const base = { ...specRef.current, task_config_overrides: {} };
        const r = await validateYaml(base, text);
        if (r.ok) {
          setErrors([]);
          setDirty(false);
          onOverrides(r.task_config_overrides ?? {});
        } else {
          setErrors(r.errors);
        }
      } catch (e) {
        setReqError(e);
      } finally {
        setChecking(false);
      }
    }, YAML_DEBOUNCE_MS);
    return () => clearTimeout(id);
  }, [text, dirty, onOverrides]);

  const markers: EditorMarker[] = errors
    .filter((e) => typeof e.params?.line === "number")
    .map((e) => ({ line: e.params!.line as number, message: errorText(e) }));
  const paths = overridePaths(spec.task_config_overrides ?? {});

  return (
    <Card
      size="small"
      title={t("templates:yaml.title")}
      extra={
        <Space size={4}>
          {checking ? <Tag>{t("templates:yaml.checking")}</Tag> : null}
          {dirty && !checking ? <Tag color="orange">{t("templates:yaml.pending")}</Tag> : null}
        </Space>
      }
    >
      <Typography.Paragraph type="secondary" style={{ fontSize: 12 }}>
        {t("templates:yaml.help")}
      </Typography.Paragraph>
      <CodeEditor
        language="yaml"
        value={text}
        ariaLabel={t("templates:yaml.editor")}
        minHeight="360px"
        markers={markers}
        onFocus={() => setFocused(true)}
        onBlur={() => setFocused(false)}
        onChange={(v) => {
          setText(v);
          setDirty(true);
        }}
      />
      {errors.length ? (
        <Alert
          style={{ marginTop: 8 }}
          type="error"
          showIcon
          message={t("templates:yaml.invalid")}
          description={
            <ul style={{ margin: 0, paddingInlineStart: 18 }}>
              {errors.map((e, i) => (
                <li key={i}>{errorText(e)}</li>
              ))}
            </ul>
          }
        />
      ) : null}
      {reqError ? <ErrorAlert error={reqError} compact /> : null}
      {paths.length ? (
        <div style={{ marginTop: 8 }}>
          <Typography.Text type="secondary">{t("templates:yaml.overrides")}</Typography.Text>{" "}
          {paths.map((p) => (
            <Tag key={p} color="orange">
              {p}
            </Tag>
          ))}
        </div>
      ) : null}
    </Card>
  );
}
