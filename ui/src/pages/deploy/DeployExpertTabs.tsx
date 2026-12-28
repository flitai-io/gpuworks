import { useState } from "react";
import { Badge } from "../../components/ui/badge";
import { Tabs, TabsList, TabItem, TabPanel } from "../../ui-kit/Tabs";
import type {
  EngineProfile,
  EvaluateResponse,
  ImageCatalogEntry,
  ImageSeries,
  Model,
  Node,
  PartitionCapability,
  PreflightSummary,
} from "../../api";
import { useTranslation } from "react-i18next";
import DeployImageFields from "./DeployImageFields";
import DeployModelStep from "./DeployModelStep";
import DeployPerformanceStep from "./DeployPerformanceStep";
import DeployResourceStep from "./DeployResourceStep";

// Mount on first visit and keep local editor state across tab changes.
export default function DeployExpertTabs({
  initialTab,
  engineProfile,
  startTimeoutDefaultSec,
  templateShmBytes,
  selectedEngine,
  selectedModel,
  selectedNode,
  selectedPartitionCapability,
  engines,
  images,
  imageMode,
  imageSeriesLoading,
  selectedSeriesID,
  selectedVersionID,
  selectedImage,
  inferenceSeries,
  autoResolutionText,
  runtimeSeries,
  evalResult,
  evaluating = false,
}: {
  initialTab?: "resource";
  engineProfile?: EngineProfile;
  startTimeoutDefaultSec?: number;
  // The /dev/shm size the selected template spec states (shm_bytes), if any.
  templateShmBytes?: number;
  selectedEngine: string;
  selectedModel?: Model;
  selectedNode?: Node;
  selectedPartitionCapability?: PartitionCapability;
  engines: { data?: EngineProfile[] | null; loading: boolean };
  images: ImageCatalogEntry[];
  imageMode?: string;
  imageSeriesLoading: boolean;
  selectedSeriesID?: number;
  selectedVersionID?: number;
  selectedImage?: string;
  inferenceSeries: ImageSeries[];
  autoResolutionText: string;
  runtimeSeries?: ImageSeries;
  evalResult: EvaluateResponse | null;
  evaluating?: boolean;
}) {
  const { t } = useTranslation("deploy");
  const [visited, setVisited] = useState<string[]>([initialTab ?? "model"]);
  return (
    <section className="deploy-expert-card">
      <div className="deploy-expert-heading">
        <div>
          <h4 className="mb-2 text-body font-semibold">{t("expert.allParams")}</h4>
          <span className="text-fg-muted">
            {t("expert.dictionaryDescription")}
          </span>
        </div>
        <Badge color="blue" size="sm">
          {t("expert.paramCount", {
            count: engineProfile?.param_specs?.length || 0,
          })}
        </Badge>
      </div>
      <Tabs defaultValue={initialTab ?? "model"} variant="underline"
        onValueChange={tab => setVisited(previous => previous.includes(tab) ? previous : [...previous, tab])}>
        <TabsList>
          <TabItem value="model" label={t("page.step.model")} />
          <TabItem value="performance" label={t("page.step.performance")} />
          <TabItem value="resource" label={t("page.step.resource")} />
          <TabItem value="runtime" label={t("page.step.runtime")} />
        </TabsList>
        <TabPanel value="model" keepMounted>
          {visited.includes("model") && (
            <DeployModelStep
              profile={engineProfile}
              engine={selectedEngine}
              model={selectedModel}
            />
          )}
        </TabPanel>
        <TabPanel value="performance" keepMounted>
          {visited.includes("performance") && (
            <DeployPerformanceStep
              profile={engineProfile}
              engine={selectedEngine}
              model={selectedModel}
            />
          )}
        </TabPanel>
        <TabPanel value="resource" keepMounted>
          {visited.includes("resource") && (
            <DeployResourceStep
              profile={engineProfile}
              eligibleNodes={evalResult?.eligible_nodes}
              selectedNode={selectedNode}
              capability={selectedPartitionCapability}
              preflight={
                evalResult?.preflight as PreflightSummary | undefined
              }
              result={evalResult}
              evaluating={evaluating}
            />
          )}
        </TabPanel>
        <TabPanel value="runtime" keepMounted>
          {visited.includes("runtime") && (
            <>
              <h4 className="mb-2 text-body font-semibold">
                {t("page.step.runtime")}
              </h4>
              <DeployImageFields
                engines={engines}
                startTimeoutDefaultSec={startTimeoutDefaultSec}
                templateShmBytes={templateShmBytes}
                imageMode={
                  (imageMode as "auto" | "catalog" | "custom") || "auto"
                }
                inferenceSeries={inferenceSeries}
                imageSeriesLoading={imageSeriesLoading}
                selectedSeriesID={selectedSeriesID}
                catalogVersions={images.filter(
                  (image) =>
                    image.series_id === selectedSeriesID &&
                    image.effective_enabled !== false &&
                    !image.deprecated,
                )}
                selectedImage={selectedImage}
                autoResolutionText={autoResolutionText}
                selectedModel={selectedModel}
                chosenCatalogImage={images.find(
                  (image) => image.id === selectedVersionID,
                )}
                runtimeSeries={runtimeSeries}
                compatibilityWarnings={evalResult?.warnings ?? []}
              />
            </>
          )}
        </TabPanel>
      </Tabs>
    </section>
  );
}
