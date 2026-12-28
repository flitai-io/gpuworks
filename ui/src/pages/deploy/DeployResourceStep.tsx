import { useEffect } from "react";
import { DisabledScope } from "../../ui-kit/DisabledScope";
import { Segmented } from "../../ui-kit/Segmented";
import { Input } from "../../components/ui/input";
import { MultiSelect } from "../../ui-kit/MultiSelect";
import { NumberInput } from "../../ui-kit/NumberInput";
import { Switch } from "../../ui-kit/Switch";
import { Alert } from "../../pages/DeploymentControls";
import { Badge } from "../../components/ui/badge";
import { useDeployFormInstance, useDeployWatch, DeployField } from "../../ui-kit/form/DeployForm";
import type {
  EngineProfile,
  EligibleNode,
  EvaluateResponse,
  Node,
  PartitionCapability as Capability,
  PreflightSummary,
} from "../../api";
import { useTranslation } from "react-i18next";
import { productMessageText } from "../../apiError";
import { CheckStatusBadge } from "../../checkStatus";
import { nodeDisplayName } from "../../nodeDisplay";
import PartitionCapability from "../../components/PartitionCapability";
import NodePlacementLabels from "../../components/NodePlacementLabels";
import EligibleNodePicker from "./EligibleNodePicker";
import DeployParallelFields from "./DeployParallelFields";
import { gpuSelectOptions, nativeSliceLabel } from "./gpuOptions";
import { LockedHint, useControlLocked } from "./DeployEditContext";
import DeployYieldPolicyField from "./DeployYieldPolicyField";
import AutoGroupPreview from "./DeployAutoGroupPreview";

const ONLINE = { state: ["online"] };

// The node choices search online nodes on the server and render its
// eligibility answer (EligibleNodePicker): ineligible ones carry their
// reasons. Before the first evaluation every online node is optionable.
export default function DeployResourceStep({
  profile,
  eligibleNodes,
  selectedNode,
  capability,
  preflight,
  result,
  evaluating = false,
}: {
  profile?: EngineProfile;
  eligibleNodes?: EligibleNode[];
  selectedNode?: Node;
  capability?: Capability;
  preflight?: PreflightSummary;
  result: EvaluateResponse | null;
  evaluating?: boolean;
}) {
  const { t } = useTranslation("deploy");
  const { t: tc } = useTranslation("common");
  const form = useDeployFormInstance();
  const watchOptions = { form, preserve: true } as const;
  const nodeMode =
    useDeployWatch("node_selection_mode", watchOptions) || "manual";
  const [nodeCount, selectedGPUs = []] = useDeployWatch(
    (values) => [values.nnodes, values.gpu_indexes as number[] | undefined] as const, watchOptions,
  ) ?? [];
  const nnodes = Number(nodeCount || 1);
  // A multi-node group is placed by the platform unless the deployer names
  // its nodes (the quick form's switch, here as a form control).
  const groupAuto = useDeployWatch("units_placement", watchOptions) !== "manual";
  const vramRaw = useDeployWatch<number | undefined>("vram_limit_gib", watchOptions);
  const vramLimit = Number(vramRaw || 0);
  const nativeSlice = nodeMode === "manual" ? nativeSliceLabel(selectedNode?.gpus, selectedGPUs, t) : undefined;
  useEffect(() => {
    if (nativeSlice && vramRaw !== undefined) {
      form.setFieldValue("vram_limit_gib", undefined);
    }
  }, [form, nativeSlice, vramRaw]);
  const supportsPartition = !nativeSlice && capability?.status === "ready";
  // What an edit of the deployment cannot change (see DeployEditContext).
  const modeLocked = useControlLocked("placement_mode");
  const nodeLocked = useControlLocked("node");
  const nodesLocked = useControlLocked("nodes");
  const topologyLocked = useControlLocked("topology");
  const replicasLocked = useControlLocked("replicas");
  const vramLocked = useControlLocked("vram_limit");
  const rankLocked = useControlLocked("rank_address");
  return (
    <div>
      <h4 className="mb-2 text-body font-semibold">{t("resource.title")}</h4>
      <NodePlacementLabels scope={ONLINE} />
      <div className="mt-4 grid grid-cols-24 gap-4">
        <div className="min-w-0 col-span-24 md:col-span-12">
          <DeployField
            label={t("resource.targetNode")}
            name="node_selection_mode"
          >
            {field => <DisabledScope disabled={modeLocked}><Segmented {...field} options={[
                { value: "auto", label: t("resource.autoSelect") },
                { value: "manual", label: t("resource.manualSelect") },
              ]} label={t("resource.targetNode")} /></DisabledScope>}
          </DeployField>
        </div>
        <div className="min-w-0 col-span-24 md:col-span-12">
          {nodeMode === "manual" ? (
            <DeployField
              label={t("resource.onlineNode")}
              name="node_uuid"
              rules={[{ required: true, message: t("resource.nodeRequired") }]}
            >
              <EligibleNodePicker eligibleNodes={eligibleNodes} disabled={nodeLocked} />
            </DeployField>
          ) : (
            <DeployField label={t("resource.autoResult")}>
              <Input readOnly value={
                  selectedNode
                    ? `${nodeDisplayName(selectedNode)} · ${selectedNode.gpu_count} GPU`
                    : t("resource.noNode")
                } />
            </DeployField>
          )}
        </div>
        <div className="min-w-0 col-span-24 md:col-span-12">
          <DeployField
            label={t("resource.gpuSelection")}
            name="gpu_indexes"
            getValueProps={value => ({ value: Array.isArray(value) ? value.map(String) : [] })}
            normalize={value => (value as string[]).map(Number)}
            extra={t("resource.gpuSelectionHelp")}
          >
            <MultiSelect
              placeholder={t("resource.autoSelect")}
              options={gpuSelectOptions(selectedNode?.gpus, tc, nodeMode === "manual" && nnodes <= 1 ? { nodeUUID: selectedNode?.uuid ?? "", candidates: result?.gpu_candidates, pending: evaluating, selected: selectedGPUs, t } : undefined).map(option => ({ ...option, value: String(option.value) }))}
              clearable
            />
          </DeployField>
        </div>
        <DeployParallelFields
          result={result}
          profile={profile}
          multi={nnodes > 1}
          autoPlaced={nnodes > 1 && groupAuto}
          tpLabel={t("resource.tensorParallel")}
          ppLabel={t("resource.pipelineParallel")}
          wrap={(field, key) => (
            <div key={key} className="min-w-0 col-span-24 md:col-span-12">
              {field}
            </div>
          )}
        />
        <div className="min-w-0 col-span-24 md:col-span-12">
          <DeployField label={t("resource.nodeCount")} name="nnodes">
            <NumberInput style={{ width: "100%" }} min={1} max={16} disabled={topologyLocked} />
          </DeployField>
        </div>
        <div className="min-w-0 col-span-24 md:col-span-12">
          <DeployField
            label={t("catalog.replicas")}
            name="replicas"
            extra={t("catalog.replicasHelp")}
            rules={[
              {
                validator: (_, value) =>
                  nnodes > 1 && Number(value || 1) !== 1
                    ? Promise.reject(
                        new Error(t("catalog.replicasDistributed")),
                      )
                    : Promise.resolve(),
              },
            ]}
          >
            <NumberInput style={{ width: "100%" }} min={1} max={nnodes > 1 ? 1 : 32} disabled={replicasLocked} />
          </DeployField>
        </div>
        <div className="min-w-0 col-span-24 md:col-span-12">
          <DeployField
            label={t("resource.sleepable")}
            name="sleepable"
            valuePropName="checked"
            extra={!profile?.sleep.supported ? t("workbench.engineUnsupported") : undefined}
          >
            <Switch label={t("resource.sleepable")} labelVisibility="sr-only" disabled={!profile?.sleep.supported} />
          </DeployField>
        </div>
        <div className="min-w-0 col-span-24 md:col-span-12">
          <DeployYieldPolicyField eligibility={result?.yield_policy_eligible} />
        </div>
        <DeployField name="partition_backend" hidden>
          <Input />
        </DeployField>
        <div className="min-w-0 col-span-24">
          <PartitionCapability capability={capability} />
        </div>
        {supportsPartition ? (
          <div className="min-w-0 col-span-24 md:col-span-12">
            <DeployField
              label={t("resource.partition")}
              name="vram_limit_gib"
              extra={t("resource.partitionHelp")}
            >
              <NumberInput style={{ width: "100%" }} min={1} placeholder={t("resource.fullGpu")} disabled={vramLocked} />
            </DeployField>
          </div>
        ) : (
          <div className="min-w-0 col-span-24 md:col-span-12">
            <Alert type="info" showIcon message={
                nativeSlice ?? (nodeMode === "auto"
                  ? t("resource.dgpuUnavailablePool")
                  : t("resource.dgpuUnavailable"))
              } />
          </div>
        )}
        {supportsPartition &&
          capability?.maturity === "experimental" &&
          vramLimit > 0 && (
            <div className="min-w-0 col-span-24">
              <Alert
                type="warning"
                showIcon
                message={t("resource.experimentalBackendTitle")}
                description={t("resource.experimentalBackendDescription")}
              />
            </div>
          )}
        {nnodes > 1 && (
          <>
            <div className="min-w-0 col-span-24 md:col-span-12">
              <DeployField
                label={t("resource.groupPlacement")}
                name="units_placement"
                getValueProps={(value) => ({ value: value ?? "auto" })}
              >
                {field => <DisabledScope disabled={modeLocked}><Segmented {...field} options={[
                    { value: "auto", label: t("resource.autoSelect") },
                    { value: "manual", label: t("resource.manualSelect") },
                  ]} label={t("resource.groupPlacement")} /></DisabledScope>}
              </DeployField>
            </div>
            {groupAuto ? (
              <div className="min-w-0 col-span-24">
                <AutoGroupPreview result={result} loading={Boolean(evaluating)} ready />
              </div>
            ) : (
              <>
            <div className="min-w-0 col-span-24">
              <DeployField
                label={t("resource.distributedNodes")}
                name="distributed_nodes"
                rules={[
                  {
                    required: true,
                    message: t("resource.distributedNodesRequired", {
                      count: nnodes,
                    }),
                  },
                ]}
              >
                <EligibleNodePicker
                  mode="multiple"
                  maxCount={nnodes}
                  disabled={nodesLocked}
                  eligibleNodes={eligibleNodes}
                  rankAddress={{ suffix: t("resource.addressMissing") }}
                />
              </DeployField>
            </div>
            <div className="min-w-0 col-span-24 md:col-span-8">
              <DeployField label={t("resource.masterAddress")} name="master_addr">
                <Input placeholder={t("resource.masterAddressPlaceholder")} disabled={rankLocked} />
              </DeployField>
            </div>
              </>
            )}
            <div className="min-w-0 col-span-24 md:col-span-8">
              <DeployField label={t("resource.masterPort")} name="master_port">
                <NumberInput style={{ width: "100%" }} min={1024} max={65535} disabled={rankLocked} />
              </DeployField>
            </div>
            <div className="min-w-0 col-span-24 md:col-span-8">
              <DeployField label={t("resource.group")} name="dist_group">
                <Input placeholder="qwen-prod" disabled={rankLocked} />
              </DeployField>
            </div>
            <div className="min-w-0 col-span-24">
              {preflight && (
                <span className="inline-flex items-center flex-wrap gap-2">
                  <Badge status={preflight.ok ? "success" : "danger"} size="sm">
                    {t(
                      preflight.ok
                        ? "resource.preflightPassed"
                        : "resource.preflightFailed",
                    )}
                  </Badge>
                  {(preflight.checks ?? [])
                    .filter((check) => check.status !== "pass")
                    .map((check, index) => (
                      <span key={`${check.id}-${index}`}>
                        <CheckStatusBadge status={check.status} />{" "}
                        {productMessageText(tc, { code: check.code, params: check.params, message: check.message ?? "" })}
                      </span>
                    ))}
                </span>
              )}
            </div>
          </>
        )}
      </div>
      <LockedHint controls={["placement_mode", "node", "nodes", "topology", "replicas", "vram_limit", "rank_address"]} />
    </div>
  );
}
