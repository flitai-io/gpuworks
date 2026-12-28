import { Button } from "../../components/ui/button";
import { Badge } from "../../components/ui/badge";
import { Facts } from "../../ui-kit/Facts";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import type { EngineProfile, Node } from "../../api";
import type { UpgradePhase } from "../../agentUpgrade";
import KVDiskKernelWarning from "../../components/KVDiskKernelWarning";
import { GPUProbeFailedTag } from "../../components/NodeAcceleratorWarnings";
import GPUIsolationNotice, { GPUIsolationTag } from "../../components/NodeGPUIsolation";
import UCXNetlinkHangNotice, { UCXNetlinkHangTag } from "../../components/NodeUCXNetlinkHang";
import { NodeConnectionBadge } from "../../components/NodeConnectionBadge";
import NodeNetworksCard from "../../components/NodeNetworksCard";
import NodePullProxy from "../../components/NodePullProxy";
import { NodeSSHAccess } from "../../components/NodeRecoveryControls";
import { NodeServerDialAddress, NodeServerURL } from "../../components/NodeConnectionAddresses";
import RuntimeFallbackNotice from "../../components/RuntimeFallbackNotice";
import SlurmNodeNotice from "../../components/SlurmNodeNotice";
import RuntimePluginStatus from "../../components/RuntimePluginStatus";
import { SystemLabelTags } from "../../components/SystemLabelTags";
import { formatTime } from "../../i18n/datetime";
import { runtimeLabel } from "../../nodeDisplay";
import DetailSection from "../../components/detail/DetailSection";
import NodeDiskUsage from "./NodeDiskUsage";
import NodeConnectionDiagnostics from "../../components/NodeConnectionDiagnostics";

// NodeBasicTab is the node detail's overview tab: the node itself, its
// container runtime, its storage and how it is reached.
export default function NodeBasicTab({
  node,
  engines,
  upgradePhase,
  runtimeLoading,
  onRename,
  onRuntime,
  onUpdated,
}: {
  node: Node;
  engines?: EngineProfile[] | null;
  upgradePhase?: UpgradePhase;
  runtimeLoading: boolean;
  onRename: () => void;
  onRuntime: (value: string) => void;
  onUpdated: (node: Node) => void;
}) {
  const { t } = useTranslation("nodes");
  const labels = Object.entries(node.labels ?? {});
  return (
    <>
      <DetailSection title={t("detail.section.node")}>
        <Facts items={[
          { key: "detail.name", label: t("detail.name"), value: <>
            <div className="flex items-center gap-2">
              <span className="min-w-0 [overflow-wrap:anywhere]">{node.name || "—"}</span>
              <Button className="shrink-0" variant="secondary" size="sm" onClick={onRename}>
                {t("action.edit")}
              </Button>
            </div>
          </> },
          { key: "column.status", label: t("column.status"), value: <>
            <div className="flex items-center flex-wrap gap-1">
              <NodeConnectionBadge node={node} />
              <GPUProbeFailedTag node={node} />
              <GPUIsolationTag node={node} />
              <UCXNetlinkHangTag node={node} />
            </div>
            <div>
              {t("connectionDiagnostics.lastSeen")}: {formatTime(node.last_seen_at, t("connectionDiagnostics.unknown"))}
            </div>
          </> },
          { key: "UUID", label: "UUID", value: node.uuid },
          { key: "detail.agentVersion", label: t("detail.agentVersion"), value: <>
            {node.agent_version || "—"}
            {upgradePhase === "waiting" && (
              <Badge status="info" style={{ marginLeft: 8 }}>
                {t("upgrade.inProgress")}
              </Badge>
            )}
          </> },
          { key: "detail.os", label: t("detail.os"), value: <>
            {node.os} / {node.arch} · {t("detail.kernel")} {node.kernel || "—"}
            <KVDiskKernelWarning kernel={node.kernel} engines={engines} />
          </> },
          { key: "CPU", label: "CPU", value: <>
            {node.cpu_model || "—"} ({t("cpuCores", { count: node.cpu_cores })})
          </> },
          { key: "column.memory", label: t("column.memory"), value: <>{node.mem_total_gib.toFixed(1)} GiB</> },
          ...(node.last_reject_reason ? [
            { key: "column.lastReject", label: t("column.lastReject"), value: <>
              {node.last_reject_reason}
              {node.last_reject_at ? ` · ${formatTime(node.last_reject_at)}` : ""}
            </> },
          ] : []),
          { key: "systemLabels.title", label: t("systemLabels.title"), value: <SystemLabelTags labels={node.system_labels} /> },
          { key: "labels.title", label: t("labels.title"), value: <>
            {labels.length > 0 ? (
              <div className="flex items-center flex-wrap gap-1">
                {labels.map(([key, value]) => (
                  <Badge className="h-auto whitespace-normal break-all" key={key}>
                    {key}={value}
                  </Badge>
                ))}
              </div>
            ) : (
              "—"
            )}
          </> },
        ]} />
      </DetailSection>

      <DetailSection title={t("detail.section.runtime")}>
        <Facts items={[
          { key: "detail.runtime", label: t("detail.runtime"), value: <>
            <div className="flex flex-col gap-1">
              {node.runtime_choices?.length ? (
                <OptionSelect
                  aria-label={t("runtime.select")}
                  size="sm"
                  style={{ minWidth: 200 }}
                  value={node.runtime_preference || node.runtime_driver || undefined}
                  aria-busy={runtimeLoading}
                  prefix={runtimeLoading && <ConsoleIcon.refresh size={14} className="motion-safe:animate-spin" />}
                  placeholder={t("runtime.select")}
                  onKeyDownCapture={event => {
                    // Closed Select typeahead commits immediately. Only a confirmed choice may change the node.
                    if (event.currentTarget.getAttribute("aria-expanded") === "false" &&
                        event.key.length === 1 && event.key !== " " && !event.ctrlKey && !event.metaKey && !event.altKey) {
                      event.stopPropagation();
                      if (!event.nativeEvent.isComposing) event.currentTarget.click();
                    }
                  }}
                  onChange={onRuntime}
                  options={node.runtime_choices.map((value) => ({
                    value,
                    label:
                      value === "auto" && node.runtime_driver
                        ? t("runtime.autoCurrent", { runtime: runtimeLabel(node.runtime_driver) })
                        : runtimeLabel(value),
                  }))}
                />
              ) : (
                <span>{node.runtime_driver ? runtimeLabel(node.runtime_driver) : "—"}</span>
              )}
              <RuntimeFallbackNotice node={node} />
              <SlurmNodeNotice node={node} />
              <GPUIsolationNotice node={node} />
              <UCXNetlinkHangNotice node={node} />
            </div>
          </> },
          { key: "detail.runtimePlugin", label: t("detail.runtimePlugin"), value: <RuntimePluginStatus node={node} /> },
        ]} />
      </DetailSection>

      <DetailSection title={t("detail.section.storage")}>
        <Facts items={[
          { key: "detail.disk", label: t("detail.disk"), value: <>{node.disk_total_gib.toFixed(1)} GiB</> },
        ]} />
        {/* The usage table runs the drawer's full width; inside a value cell its paths wrapped. */}
        <div className="detail-block" aria-label={t("diskUsage.title")}>
          <NodeDiskUsage node={node} />
        </div>
      </DetailSection>

      <DetailSection title={t("detail.section.network")}>
        <Facts items={[
          { key: "detail.connectionMode", label: t("detail.connectionMode"), value: formatConnection(node, t) },
          { key: "detail.sshChannel", label: t("detail.sshChannel"), value: <NodeSSHAccess node={node} onUpdated={onUpdated} /> },
          { key: "detail.managementAddress", label: t("detail.managementAddress"), value: node.management_address || "—" },
          { key: "detail.sourceAddress", label: t("detail.sourceAddress"), value: node.last_remote_addr || "—" },
          { key: "detail.serverExternalAddress", label: t("detail.serverExternalAddress"), value: <NodeServerURL node={node} onUpdated={onUpdated} /> },
          { key: "detail.agentExternalAddress", label: t("detail.agentExternalAddress"), value: <NodeServerDialAddress node={node} onUpdated={onUpdated} /> },
          { key: "detail.agentListenAddress", label: t("detail.agentListenAddress"), value: <>
            {node.server_dial_listen ||
              (node.server_dial_address ? `:${node.server_dial_address.split(":").pop()}` : "—")}
          </> },
        ]} />
        <div className="detail-cards">
          <NodeConnectionDiagnostics nodeUUID={node.uuid} />
          <NodeNetworksCard nodeUUID={node.uuid} />
          <NodePullProxy nodeUUID={node.uuid} />
        </div>
      </DetailSection>
    </>
  );
}

function formatConnection(node: Node, t: TFunction<"nodes">): string {
  if (node.connect_mode === "server_dial") {
    return node.server_dial_address
      ? t("connection.serverDialAddress", { address: node.server_dial_address })
      : t("connection.serverDial");
  }
  return t("connection.agentDial");
}
