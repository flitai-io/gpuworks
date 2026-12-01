import { EyeOutlined } from "@ant-design/icons";
import { Button, Drawer, Space, Tabs, Typography } from "antd";
import type { ButtonProps } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import type { StudioTaskSpec } from "../../api/types";
import { ErrorAlert } from "../ErrorAlert";
import { PageSkeleton } from "../misc";
import { usePreviewSet } from "./hooks";
import { LengthPanel } from "./LengthPanel";
import { PreviewStatus } from "./PreviewStatus";
import { QuestionBrowser, type Order } from "./QuestionBrowser";

export type PreviewTab = "questions" | "lengths";

function PreviewBody({ spec, initialTab }: { spec: StudioTaskSpec; initialTab: PreviewTab }) {
  const { t } = useTranslation();
  const preview = usePreviewSet(spec);
  const [tab, setTab] = useState<PreviewTab>(initialTab);
  const [order, setOrder] = useState<Order>("index");
  const [lengthsKey, setLengthsKey] = useState<string | undefined>(undefined);
  const set = preview.data;
  if (preview.error) return <ErrorAlert error={preview.error} onRetry={preview.retry} />;
  if (!set) return <PageSkeleton rows={5} />;
  const ready = set.units.some((u) => u.state === "ready");
  const allReady = set.units.every((u) => u.state === "ready");
  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      <Typography.Text type="secondary">
        {t("preview:summary", {
          benchmarks: set.units.length,
          total: set.total.toLocaleString(),
          limit: set.limit ?? t("preview:noLimit"),
        })}
      </Typography.Text>
      <PreviewStatus set={set} onDownload={preview.download} onCancel={() => void preview.cancel()} />
      {ready ? (
        <Tabs
          activeKey={tab}
          onChange={(k) => setTab(k as PreviewTab)}
          items={[
            {
              key: "questions",
              label: t("preview:tabs.questions"),
              children: <QuestionBrowser set={set} initialOrder={order} lengthsKey={lengthsKey} />,
            },
            {
              key: "lengths",
              label: t("preview:tabs.lengths"),
              disabled: !allReady,
              children: allReady ? (
                <LengthPanel
                  set={set}
                  onShowLongest={(key) => {
                    setLengthsKey(key);
                    setOrder("longest");
                    setTab("questions");
                  }}
                />
              ) : null,
            },
          ]}
        />
      ) : null}
    </Space>
  );
}

/** Drawer with the questions a spec would ask and their input lengths. Mounted content only while open. */
export function QuestionPreviewDrawer({
  open,
  onClose,
  spec,
  title,
  initialTab = "questions",
}: {
  open: boolean;
  onClose: () => void;
  spec: StudioTaskSpec | null;
  title: string;
  initialTab?: PreviewTab;
}) {
  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={title}
      aria-label={title}
      width={Math.min(960, typeof window !== "undefined" ? window.innerWidth : 960)}
    >
      {open && spec ? <PreviewBody spec={spec} initialTab={initialTab} /> : null}
    </Drawer>
  );
}

/** "看看题目" button + its drawer. `spec` is built lazily when the button is pressed. */
export function PreviewButton({
  spec,
  title,
  label,
  initialTab,
  ...button
}: {
  spec: () => StudioTaskSpec;
  title: string;
  label?: string;
  initialTab?: PreviewTab;
} & Omit<ButtonProps, "onClick" | "title">) {
  const { t } = useTranslation();
  const [open, setOpen] = useState<StudioTaskSpec | null>(null);
  return (
    <>
      <Button
        icon={<EyeOutlined />}
        {...button}
        onClick={(e) => {
          e.stopPropagation();
          setOpen(spec());
        }}
        onKeyDown={(e) => e.stopPropagation()}
      >
        {label ?? t("preview:button")}
      </Button>
      {/* React events bubble out of the drawer's portal to our parents (e.g. a selectable card): stop them here. */}
      <span onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
        <QuestionPreviewDrawer
          open={!!open}
          onClose={() => setOpen(null)}
          spec={open}
          title={title}
          initialTab={initialTab}
        />
      </span>
    </>
  );
}
