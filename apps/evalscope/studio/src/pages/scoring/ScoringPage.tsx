import { Tabs, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";
import { PageHeader } from "../../components/misc";
import { ExtractorsTab } from "./ExtractorsTab";
import { JudgesTab } from "./JudgesTab";
import { MetricsTab } from "./MetricsTab";
import { ScorersTab } from "./ScorersTab";
import { StructuredTab } from "./StructuredTab";

export const SCORING_TABS = ["metrics", "extractors", "judges", "scorers", "structured"] as const;
export type ScoringTab = (typeof SCORING_TABS)[number];

export default function ScoringPage() {
  const { t } = useTranslation();
  const [params, setParams] = useSearchParams();
  const raw = params.get("tab");
  const tab: ScoringTab = SCORING_TABS.find((x) => x === raw) ?? "metrics";

  return (
    <>
      <PageHeader
        title={t("scoring:page.title")}
        sub={<Typography.Text type="secondary">{t("scoring:page.subtitle")}</Typography.Text>}
      />
      <Tabs
        activeKey={tab}
        onChange={(k) => setParams({ tab: k }, { replace: true })}
        items={[
          { key: "metrics", label: t("scoring:tabs.metrics"), children: <MetricsTab /> },
          { key: "extractors", label: t("scoring:tabs.extractors"), children: <ExtractorsTab /> },
          { key: "judges", label: t("scoring:tabs.judges"), children: <JudgesTab /> },
          { key: "scorers", label: t("scoring:tabs.scorers"), children: <ScorersTab /> },
          { key: "structured", label: t("structured:tab.label"), children: <StructuredTab /> },
        ]}
      />
    </>
  );
}
