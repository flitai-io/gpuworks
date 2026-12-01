import { Card, Collapse, Space, Tag, Typography } from "antd";
import { useTranslation } from "react-i18next";
import type { PreviewSample } from "../../api/types";
import { JsonView } from "../misc";

type Part = { type?: string; text?: string };
type Message = { role?: string; content?: string | Part[] | null };

const ROLE_COLORS: Record<string, string> = { system: "purple", user: "blue", assistant: "green", tool: "orange" };
const LETTERS = "ABCDEFGHIJKLMNOPQRSTUVWXYZ";
const MESSAGE_STYLE = {
  margin: "4px 0 0",
  maxHeight: 360,
  overflow: "auto",
  fontSize: 13,
  lineHeight: 1.55,
  background: "var(--studio-code-bg)",
  padding: "8px 10px",
  borderRadius: 4,
  whiteSpace: "pre-wrap",
  wordBreak: "break-word",
} as const;

function contentText(content: Message["content"]): string {
  if (typeof content === "string") return content;
  if (Array.isArray(content))
    return content.map((p) => (typeof p.text === "string" ? p.text : `[${p.type ?? "part"}]`)).join("\n");
  return "";
}

/** One rendered question: the request messages, the choices and the reference answer. */
export function SampleCard({ sample, label }: { sample: PreviewSample; label: string }) {
  const { t } = useTranslation();
  const messages = sample.messages as Message[];
  const target = Array.isArray(sample.target) ? sample.target.join(", ") : sample.target;
  return (
    <Card
      size="small"
      data-testid="preview-sample"
      title={
        <Space size={6} wrap>
          <Typography.Text strong>{label}</Typography.Text>
          <Tag>{sample.subset}</Tag>
          <Typography.Text type="secondary">#{sample.index + 1}</Typography.Text>
          {sample.id != null && String(sample.id) !== String(sample.index) ? (
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              id {String(sample.id)}
            </Typography.Text>
          ) : null}
        </Space>
      }
      extra={
        <Space size={4}>
          {sample.tokens != null ? (
            <Tag color="geekblue">{t("preview:sample.tokens", { count: sample.tokens })}</Tag>
          ) : null}
          <Tag>{t("preview:sample.chars", { count: sample.chars })}</Tag>
        </Space>
      }
    >
      <Space direction="vertical" size={8} style={{ width: "100%" }}>
        {messages.map((m, i) => (
          <div key={i}>
            <Tag color={ROLE_COLORS[m.role ?? ""] ?? "default"}>{m.role}</Tag>
            <pre style={MESSAGE_STYLE} aria-label={t("preview:sample.message", { role: m.role, n: i + 1 })}>
              {contentText(m.content)}
            </pre>
          </div>
        ))}
        {sample.tools?.length ? (
          <Collapse
            size="small"
            items={[
              {
                key: "tools",
                label: t("preview:sample.tools", { count: sample.tools.length }),
                children: <JsonView value={sample.tools} />,
              },
            ]}
          />
        ) : null}
        {sample.choices?.length ? (
          <div>
            <Typography.Text type="secondary">{t("preview:sample.choices")}</Typography.Text>
            <ol style={{ margin: "4px 0 0", paddingInlineStart: 0, listStyle: "none" }}>
              {sample.choices.map((c, i) => (
                <li key={i}>
                  <Typography.Text strong>{LETTERS[i] ?? i + 1}.</Typography.Text> {c}
                </li>
              ))}
            </ol>
          </div>
        ) : null}
        <div>
          <Typography.Text type="secondary">{t("preview:sample.reference")}</Typography.Text>{" "}
          {target != null && target !== "" ? (
            <Typography.Text code style={{ whiteSpace: "pre-wrap" }}>
              {target}
            </Typography.Text>
          ) : (
            <Typography.Text type="secondary">{t("preview:sample.noReference")}</Typography.Text>
          )}
        </div>
      </Space>
    </Card>
  );
}
