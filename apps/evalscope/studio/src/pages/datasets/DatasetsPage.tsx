import { PlusOutlined } from "@ant-design/icons";
import { Button, Tabs } from "antd";
import { useTranslation } from "react-i18next";
import { useNavigate, useSearchParams } from "react-router-dom";
import { useBenchmarks, useInfo } from "../../api/hooks/queries";
import { PageHeader } from "../../components/misc";
import { BuiltinTab } from "./BuiltinTab";
import { CustomBenchmarks, SampleDownloads } from "./CustomBenchmarks";
import { LegacyDatasets } from "./LegacyDatasets";

type TabKey = "custom" | "legacy" | "builtin";

export default function DatasetsPage() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [sp, setSp] = useSearchParams();
  const info = useInfo();
  const benchmarks = useBenchmarks();
  const legacyOn = info.data?.features.legacy_custom_datasets === true;

  const requested = sp.get("tab");
  const tab: TabKey = requested === "builtin" ? "builtin" : requested === "legacy" && legacyOn ? "legacy" : "custom";

  const items = [
    {
      key: "custom",
      label: t("datasets:tabs.custom") + (benchmarks.data ? ` (${benchmarks.data.items.length})` : ""),
      children: <CustomBenchmarks />,
    },
    ...(legacyOn ? [{ key: "legacy", label: t("datasets:tabs.legacy"), children: <LegacyDatasets /> }] : []),
    { key: "builtin", label: t("datasets:tabs.builtin"), children: <BuiltinTab /> },
  ];

  return (
    <div>
      <PageHeader
        title={t("datasets:title")}
        sub={tab === "custom" && benchmarks.data?.items.length ? <SampleDownloads /> : undefined}
        extra={
          <Button
            type="primary"
            icon={<PlusOutlined aria-hidden />}
            onClick={() => navigate("/datasets/benchmarks/new")}
          >
            {t("datasets:custom.new")}
          </Button>
        }
      />
      <Tabs
        activeKey={tab}
        items={items}
        onChange={(k) =>
          setSp(
            (prev) => {
              const n = new URLSearchParams(prev);
              n.set("tab", k);
              return n;
            },
            { replace: true },
          )
        }
      />
    </div>
  );
}
