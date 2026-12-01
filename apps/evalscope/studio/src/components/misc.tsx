import { CheckOutlined, CopyOutlined } from "@ant-design/icons";
import { Button, Empty, Popconfirm, Progress, Skeleton, Space, Tooltip, Typography } from "antd";
import type { ReactNode } from "react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { formatRelative, formatScore, formatTime } from "../utils/format";
import type { MetricSemantics } from "../api/types";

export function PageSkeleton({ rows = 6 }: { rows?: number }) {
  const { t } = useTranslation();
  return (
    <div role="status" aria-busy="true" aria-label={t("common:state.loading")}>
      <Skeleton active paragraph={{ rows }} />
    </div>
  );
}

export function EmptyState({
  title,
  description,
  action,
}: {
  title: ReactNode;
  description?: ReactNode;
  action?: ReactNode;
}) {
  return (
    <Empty
      image={Empty.PRESENTED_IMAGE_SIMPLE}
      description={
        <Space direction="vertical" size={4}>
          <Typography.Text strong>{title}</Typography.Text>
          {description ? <Typography.Text type="secondary">{description}</Typography.Text> : null}
        </Space>
      }
    >
      {action}
    </Empty>
  );
}

export function RelativeTime({ iso }: { iso: string | null | undefined }) {
  if (!iso) return <span>—</span>;
  return (
    <Tooltip title={`${formatTime(iso)} (${Intl.DateTimeFormat().resolvedOptions().timeZone}) · ${iso}`}>
      <time dateTime={iso}>{formatRelative(iso)}</time>
    </Tooltip>
  );
}

export function CopyButton({ text, label }: { text: string; label?: string }) {
  const { t } = useTranslation();
  const [done, setDone] = useState(false);
  return (
    <Tooltip title={done ? t("common:action.copied") : (label ?? t("common:action.copy"))}>
      <Button
        size="small"
        type="text"
        aria-label={label ?? t("common:action.copy")}
        icon={done ? <CheckOutlined aria-hidden /> : <CopyOutlined aria-hidden />}
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(text);
            setDone(true);
            setTimeout(() => setDone(false), 1500);
          } catch {
            /* clipboard blocked in iframe without permission */
          }
        }}
      />
    </Tooltip>
  );
}

export function ConfirmDelete({
  onConfirm,
  children,
  title,
  disabled,
}: {
  onConfirm: () => void | Promise<unknown>;
  children: ReactNode;
  title?: ReactNode;
  disabled?: boolean;
}) {
  const { t } = useTranslation();
  return (
    <Popconfirm
      title={title ?? t("common:confirm.deleteTitle")}
      okText={t("common:action.delete")}
      cancelText={t("common:action.cancel")}
      okButtonProps={{ danger: true }}
      onConfirm={onConfirm}
      disabled={disabled}
    >
      {children}
    </Popconfirm>
  );
}

export function ProgressBar({
  processed,
  total,
  percent,
  status,
  compact,
}: {
  processed: number;
  total: number;
  percent?: number;
  status?: "active" | "exception" | "success" | "normal";
  compact?: boolean;
}) {
  const p = percent ?? (total ? Math.round((processed / total) * 1000) / 10 : 0);
  return (
    <div style={{ display: "flex", alignItems: "center", gap: 8, minWidth: compact ? 120 : 200 }}>
      <Progress
        percent={p}
        size="small"
        status={status}
        showInfo={false}
        style={{ flex: 1, margin: 0 }}
        aria-label={`${processed}/${total}`}
      />
      <Typography.Text type="secondary" style={{ whiteSpace: "nowrap", fontVariantNumeric: "tabular-nums" }}>
        {Math.round(p)}% {compact ? null : `· ${processed}/${total}`}
      </Typography.Text>
    </div>
  );
}

export function ScoreText({
  score,
  semantics,
  display,
  delta,
}: {
  score: number | null | undefined;
  semantics?: MetricSemantics | null;
  display?: string | null;
  delta?: number | null;
}) {
  const text = display ?? formatScore(score, semantics);
  const lowerBetter = semantics?.direction === "lower_is_better";
  let deltaNode: ReactNode = null;
  if (delta != null && Number.isFinite(delta) && delta !== 0) {
    const good = lowerBetter ? delta < 0 : delta > 0;
    deltaNode = (
      <Typography.Text type={good ? "success" : "danger"} style={{ marginInlineStart: 6, fontSize: 12 }}>
        {delta > 0 ? "↑" : "↓"}
        {Math.abs(delta * 100).toFixed(1)}
      </Typography.Text>
    );
  }
  return (
    <span style={{ fontVariantNumeric: "tabular-nums" }}>
      {text}
      {deltaNode}
    </span>
  );
}

export function JsonView({ value, maxHeight = 320 }: { value: unknown; maxHeight?: number }) {
  return (
    <pre
      style={{
        margin: 0,
        maxHeight,
        overflow: "auto",
        fontSize: 12,
        background: "var(--studio-code-bg)",
        padding: 8,
        borderRadius: 2,
        whiteSpace: "pre-wrap",
        wordBreak: "break-word",
      }}
    >
      {typeof value === "string" ? value : JSON.stringify(value, null, 2)}
    </pre>
  );
}

export function PageHeader({ title, extra, sub }: { title: ReactNode; extra?: ReactNode; sub?: ReactNode }) {
  return (
    <div className="studio-page-header">
      <div style={{ minWidth: 0 }}>
        <Typography.Title level={4} style={{ margin: 0 }}>
          {title}
        </Typography.Title>
        {sub ? <div style={{ marginTop: 4 }}>{sub}</div> : null}
      </div>
      {extra ? <Space wrap>{extra}</Space> : null}
    </div>
  );
}
