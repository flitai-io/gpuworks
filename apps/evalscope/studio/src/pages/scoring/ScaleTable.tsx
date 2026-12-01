import { ArrowDownOutlined, ArrowUpOutlined, DeleteOutlined, PlusOutlined } from "@ant-design/icons";
import { Button, Input, InputNumber, Space, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { MAX_LABELS, newLabelRow, type LabelIssue, type LabelRow } from "./judgeModel";
import { moveItem } from "./shared";

/**
 * Editable scale of a pattern judge: label (what the judge answers), score
 * (0–1 given to that answer) and a description that ends up in `{scale}`.
 */
export function ScaleTable({
  value,
  onChange,
  issues,
  countIssue,
  disabled,
}: {
  value: LabelRow[];
  onChange: (v: LabelRow[]) => void;
  issues: LabelIssue[][];
  countIssue: boolean;
  disabled?: boolean;
}) {
  const { t } = useTranslation();
  const patch = (i: number, p: Partial<LabelRow>) => onChange(value.map((r, j) => (j === i ? { ...r, ...p } : r)));
  const th = { fontWeight: 500, textAlign: "left" as const, padding: "0 8px 4px 0" };

  return (
    <div>
      <table style={{ width: "100%", borderCollapse: "collapse" }}>
        <thead>
          <tr>
            <th style={{ ...th, width: "22%" }}>{t("scoring:judge.scale.label")}</th>
            <th style={{ ...th, width: 110 }}>{t("scoring:judge.scale.score")}</th>
            <th style={th}>{t("scoring:judge.scale.description")}</th>
            <th style={{ ...th, width: 110 }} />
          </tr>
        </thead>
        <tbody>
          {value.map((r, i) => {
            const n = i + 1;
            const rowIssues = issues[i] ?? [];
            return (
              <tr key={r.key} style={{ verticalAlign: "top" }}>
                <td style={{ padding: "0 8px 8px 0" }}>
                  <Input
                    aria-label={t("scoring:judge.scale.labelN", { n })}
                    value={r.label}
                    disabled={disabled}
                    status={rowIssues.some((x) => x === "empty" || x === "duplicate") ? "error" : undefined}
                    onChange={(e) => patch(i, { label: e.target.value })}
                  />
                  {rowIssues.includes("empty") ? (
                    <Typography.Text type="danger" style={{ fontSize: 12 }}>
                      {t("scoring:judge.scale.errEmpty")}
                    </Typography.Text>
                  ) : null}
                  {rowIssues.includes("duplicate") ? (
                    <Typography.Text type="danger" style={{ fontSize: 12 }}>
                      {t("scoring:judge.scale.errDuplicate")}
                    </Typography.Text>
                  ) : null}
                </td>
                <td style={{ padding: "0 8px 8px 0" }}>
                  <InputNumber
                    aria-label={t("scoring:judge.scale.scoreN", { n })}
                    step={0.1}
                    value={r.score}
                    disabled={disabled}
                    status={rowIssues.includes("range") ? "error" : undefined}
                    style={{ width: "100%" }}
                    onChange={(v) => patch(i, { score: typeof v === "number" ? v : Number.NaN })}
                  />
                  {rowIssues.includes("range") ? (
                    <Typography.Text type="danger" style={{ fontSize: 12 }}>
                      {t("scoring:judge.scale.errRange")}
                    </Typography.Text>
                  ) : null}
                </td>
                <td style={{ padding: "0 8px 8px 0" }}>
                  <Input
                    aria-label={t("scoring:judge.scale.descriptionN", { n })}
                    value={r.description}
                    disabled={disabled}
                    onChange={(e) => patch(i, { description: e.target.value })}
                  />
                </td>
                <td style={{ padding: "0 0 8px 0", whiteSpace: "nowrap" }}>
                  <Space size={0}>
                    <Button
                      type="text"
                      icon={<ArrowUpOutlined aria-hidden />}
                      aria-label={t("scoring:judge.scale.moveUp", { n })}
                      disabled={disabled || i === 0}
                      onClick={() => onChange(moveItem(value, i, i - 1))}
                    />
                    <Button
                      type="text"
                      icon={<ArrowDownOutlined aria-hidden />}
                      aria-label={t("scoring:judge.scale.moveDown", { n })}
                      disabled={disabled || i === value.length - 1}
                      onClick={() => onChange(moveItem(value, i, i + 1))}
                    />
                    <Button
                      type="text"
                      danger
                      icon={<DeleteOutlined aria-hidden />}
                      aria-label={t("scoring:judge.scale.remove", { n })}
                      disabled={disabled}
                      onClick={() => onChange(value.filter((_, j) => j !== i))}
                    />
                  </Space>
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
      <Button
        icon={<PlusOutlined aria-hidden />}
        disabled={disabled || value.length >= MAX_LABELS}
        onClick={() => onChange([...value, newLabelRow()])}
      >
        {t("scoring:judge.scale.add")}
      </Button>
      {countIssue ? (
        <div role="alert" style={{ marginTop: 4 }}>
          <Typography.Text type="danger">{t("scoring:judge.scale.errCount")}</Typography.Text>
        </div>
      ) : null}
    </div>
  );
}
