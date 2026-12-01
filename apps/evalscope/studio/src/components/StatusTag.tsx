import {
  CheckCircleOutlined,
  ClockCircleOutlined,
  CloseCircleOutlined,
  ExclamationCircleOutlined,
  LoadingOutlined,
  MinusCircleOutlined,
  PauseCircleOutlined,
  SyncOutlined,
} from "@ant-design/icons";
import { Tag } from "antd";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { TaskStatus } from "../api/types";

const STYLE: Record<TaskStatus, { color: string; icon: ReactNode }> = {
  queued: { color: "default", icon: <ClockCircleOutlined aria-hidden /> },
  starting: { color: "processing", icon: <LoadingOutlined aria-hidden /> },
  running: { color: "processing", icon: <SyncOutlined spin aria-hidden /> },
  stopping: { color: "warning", icon: <LoadingOutlined aria-hidden /> },
  completed: { color: "success", icon: <CheckCircleOutlined aria-hidden /> },
  failed: { color: "error", icon: <CloseCircleOutlined aria-hidden /> },
  stopped: { color: "default", icon: <MinusCircleOutlined aria-hidden /> },
  interrupted: { color: "warning", icon: <ExclamationCircleOutlined aria-hidden /> },
};

export function StatusTag({ status, suffix }: { status: TaskStatus; suffix?: ReactNode }) {
  const { t } = useTranslation();
  const s = STYLE[status] ?? { color: "default", icon: <PauseCircleOutlined aria-hidden /> };
  return (
    <Tag color={s.color} icon={s.icon} data-status={status}>
      {t(`common:status.${status}`)}
      {suffix}
    </Tag>
  );
}
