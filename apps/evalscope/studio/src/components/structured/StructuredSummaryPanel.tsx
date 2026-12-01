import { Alert, Button, Card, Space, Statistic, Tag, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { useStructuredSummary, type CheckMode, type ErrorCategory } from "../../api/structured";
import { ModeTag } from "./StructuredCheckView";
import "./structured.css";

/**
 * Per-benchmark summary of a structured / tool-call benchmark: pass/fail, parse failures, constraint modes,
 * fallback reasons and the error categories (click one to list only those samples).
 */
export function StructuredSummaryPanel({
  taskId,
  benchmark,
  poll,
  category,
  onCategory,
}: {
  taskId: string;
  benchmark: string;
  poll: boolean;
  category: string | undefined;
  onCategory: (c: string | undefined) => void;
}) {
  const { t } = useTranslation();
  const q = useStructuredSummary(taskId, benchmark, poll);
  const s = q.data;
  if (!s || !s.kind) return null;
  const categories = Object.entries(s.categories) as [ErrorCategory, number][];
  const modes = Object.entries(s.modes) as [CheckMode, number][];
  return (
    <Card
      size="small"
      style={{ marginBottom: 12 }}
      title={t(s.kind === "tool_call" ? "structured:summary.titleTool" : "structured:summary.titleJson")}
      data-testid="structured-summary"
    >
      <Space wrap size={32} style={{ marginBottom: 8 }}>
        <Statistic title={t("structured:summary.passed")} value={s.passed} suffix={`/ ${s.checked}`} />
        <Statistic title={t("structured:summary.failed")} value={s.failed} />
        {s.kind === "json" ? (
          <Statistic title={t("structured:summary.parseFailures")} value={s.parse_failures} />
        ) : null}
        <div>
          <Typography.Text type="secondary">{t("structured:summary.modes")}</Typography.Text>
          <div style={{ marginTop: 4 }}>
            {modes.map(([m, n]) => (
              <Space key={m} size={2} style={{ marginInlineEnd: 8 }}>
                <ModeTag mode={m} />
                <span>{n}</span>
              </Space>
            ))}
          </div>
        </div>
      </Space>
      {s.fallback_reasons.length ? (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 8 }}
          message={t("structured:summary.fallback")}
          description={
            <ul style={{ margin: 0, paddingInlineStart: 18 }}>
              {s.fallback_reasons.map((r) => (
                <li key={r}>{r}</li>
              ))}
            </ul>
          }
        />
      ) : null}
      <div role="group" aria-label={t("structured:summary.categories")}>
        <Typography.Text type="secondary" style={{ marginInlineEnd: 8 }}>
          {categories.length ? t("structured:summary.categories") : t("structured:summary.noErrors")}
        </Typography.Text>
        {categories.map(([c, n]) => (
          <Tag.CheckableTag
            key={c}
            className="studio-category-filter"
            checked={category === c}
            onChange={(on) => onCategory(on ? c : undefined)}
          >
            {t(`structured:category.${c}`)} · {n}
          </Tag.CheckableTag>
        ))}
        {category ? (
          <Button type="link" size="small" onClick={() => onCategory(undefined)}>
            {t("structured:summary.clear")}
          </Button>
        ) : null}
      </div>
    </Card>
  );
}
