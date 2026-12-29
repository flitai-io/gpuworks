import { formatGPUCapacity, gpuCapacityBytes } from "../../gpuMemory";
import { useEffect, useState } from "react";
import ResourceTable from "../../components/resourceTable/ResourceTable";
import CopyButton from "../../components/CopyButton";
import EmptyState from "../../components/EmptyState";
import { Facts } from "../../ui-kit/Facts";
import { Notice } from "../../ui-kit/Notice";
import { Progress } from "../../ui-kit/Progress";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import type { GPU, Node, PartitionCapability as Capability, TopoHighlight, Topology } from "../../api";
import AcceleratorChoice, { hasAcceleratorChoice } from "../../components/AcceleratorChoice";
import GPUHealthTag, { gpuOwned } from "../../components/GPUHealth";
import { CardSchedulingControl, CardSchedulingTag } from "./CardScheduling";
import PartitionCapability from "../../components/PartitionCapability";
import TopologyGraph from "../../components/TopologyGraph";
import TopologyMatrix, { TopologySpreadNotice } from "../../components/TopologyMatrix";
import { formatTime } from "../../i18n/datetime";
import { cardHasDetail, cardKey, physicalCardKey } from "../../nodes/cardIdentity";
import { useGpuTelemetry, type GpuSnapshot } from "../../nodes/useGpuTelemetry";
import { formatFramework, formatGPUDriver } from "./nodeColumns";
import DetailSection from "../../components/detail/DetailSection";
import { detailExpandable } from "../../components/detail/DetailDrawer";

const GIB = 1024 ** 3;

// NodeGpuTab is the node detail's GPU tab: what the node's cards run on, the
// card list with each card's live readings first and its other facts in the
// expanded row, then the topology.
export default function NodeGpuTab({
  node,
  topology,
  highlight,
  onUpdated,
}: {
  node: Node;
  topology?: Topology;
  highlight?: TopoHighlight;
  onUpdated: (node: Node) => void;
}) {
  const { t } = useTranslation("nodes");
  const gpus = node.gpus;
  const hasNativeSlices = gpus.some((gpu) => gpu.physical_function_bdf);
  const telemetry = useGpuTelemetry(node.uuid, gpus);
  const [wide, setWide] = useState(() => window.matchMedia("(min-width: 992px)").matches);
  useEffect(() => {
    const media = window.matchMedia("(min-width: 992px)");
    const resize = () => setWide(media.matches);
    media.addEventListener("change", resize);
    return () => media.removeEventListener("change", resize);
  }, []);
  const numbered = gpus.some((gpu) => gpu.index >= 0);

  return (
    <>
      <DetailSection title={t("accelerators.overview")}>
        <Facts items={[
          { key: "detail.gpuDriver", label: t("detail.gpuDriver"), value: formatGPUDriver(node) },
          { key: "detail.computeFramework", label: t("detail.computeFramework"), value: formatFramework(node) },
          ...(hasAcceleratorChoice(node) ? [
            { key: "detail.accelerator", label: t("detail.accelerator"), value: <AcceleratorChoice node={node} onUpdated={onUpdated} /> },
          ] : []),
          { key: "detail.partitioningCapability", label: t("detail.partitioningCapability"), value: <>
            <div className="flex flex-col gap-1">
              {sameCapabilities(node.partition_capabilities ?? []).map(({ key, capability, count }) => (
                <div key={key} className="flex items-center gap-1">
                  <PartitionCapability capability={capability} compact />
                  {count > 1 && <span className="text-fg-muted">{t("accelerators.capabilityCards", { count })}</span>}
                </div>
              ))}
              {hasNativeSlices && <span>{t("accelerators.field.nativeVF")}</span>}
              {!hasNativeSlices && !node.partition_capabilities?.length && (
                <span className="text-fg-muted">{t("detail.partitioningCapabilityEmpty")}</span>
              )}
            </div>
          </> },
        ]} />
      </DetailSection>

      <DetailSection title={t("accelerators.list")}>
        {gpus.length === 0 ? (
          <EmptyState description={t("accelerators.empty")} />
        ) : (
          <>
            {numbered && !telemetry.hasAnyMetric && !telemetry.loading ? (
              <Notice className="mb-2.5" title={t("telemetry.waiting")}>{t("telemetry.waitingDescription")}</Notice>
            ) : (
              <p className="-mt-1 mb-2.5 text-label text-fg-muted">{t("accelerators.listHint")}</p>
            )}
            <div className="node-gpu-table">
              <ResourceTable<GPU>
                embedded
                tableId="node-gpu"
                rowKey={cardKey}
                pagination={false}
                data={gpus}
                columns={gpuColumns(t, node.uuid, telemetry.snapshotOf).filter(column => wide || column.key !== "power")}
                expandable={detailExpandable<GPU>(
                  (gpu) => <GpuExtra node={node} gpu={gpu} snapshot={telemetry.snapshotOf(gpu)} onUpdated={onUpdated} />,
                  { expand: t("accelerators.expand"), collapse: t("accelerators.collapse") },
                )}
              />
            </div>
          </>
        )}
      </DetailSection>

      {gpus.length > 0 && (
        <DetailSection title={t("accelerators.topology")}>
          <TopologySpreadNotice topology={topology} />
          <TopologyGraph topology={topology} highlight={highlight} gpus={gpus} />
          <TopologyMatrix topology={topology} />
        </DetailSection>
      )}
    </>
  );
}

function gpuColumns(t: TFunction<"nodes">, nodeUUID: string, snapshotOf: (gpu: GPU) => GpuSnapshot) {
  return [
    {
      // A card the vendor CLI does not list has no index of its own; its
      // PCI address is what names it.
      key: "index", title: "#",
      dataIndex: "index",
      width: 48,
      render: (index: number) => (index < 0 ? "—" : index),
    },
    {
      key: "model", width: 160, lines: 3, title: t("accelerators.column.model"),
      dataIndex: "name",
      render: (name: string, gpu: GPU) =>
        cardHasDetail(gpu) ? (
          <Link title={name} to={`/gpus?gpu=${encodeURIComponent(physicalCardKey({ ...gpu, node_uuid: nodeUUID }))}`} onClick={(event) => event.stopPropagation()}>
            {name}
          </Link>
        ) : (
          // Nothing is known about this card beyond what PCI says, so
          // there is no page about it to open. The address goes under the
          // name: beside it, it widened the column past the drawer.
          <div className="node-gpu-model">
            <span title={name}>{name}</span>
            {gpu.pcie_bdf && <span className="text-fg-muted">{gpu.pcie_bdf}</span>}
          </div>
        ),
    },
    {
      title: t("accelerators.column.vram"),
      key: "vram",
      width: 144,
      render: (_: unknown, gpu: GPU) => {
        const used = snapshotOf(gpu).memoryUsedBytes;
        const total = formatGPUCapacity(gpu, (bytes) => `${(bytes / GIB).toFixed(0)} GiB`);
        return (
          <div className="node-gpu-vram">
            <span className="node-gpu-num">{used == null ? "—" : (used / GIB).toFixed(1)} / {total}</span>
            {used != null && gpuCapacityBytes(gpu) !== undefined && (
              <Progress label={t("accelerators.column.vram")} value={Math.min(100, (used / gpu.memory_total_bytes) * 100)} />
            )}
          </div>
        );
      },
    },
    {
      title: <span title={t("telemetry.utilization")}>{t("accelerators.column.utilizationShort")}</span>,
      label: t("telemetry.utilization"),
      key: "utilization",
      width: 104,
      render: (_: unknown, gpu: GPU) => {
        const value = snapshotOf(gpu).utilization;
        if (value == null) return "—";
        const percent = Math.max(0, Math.min(100, value));
        return (
          <div className="node-gpu-meter">
            <Progress label={t("telemetry.utilization")} value={percent} />
            <span className="node-gpu-num">{percent.toFixed(0)}%</span>
          </div>
        );
      },
    },
    {
      title: <span title={t("telemetry.temperature")}>{t("accelerators.column.temperatureShort")}</span>,
      label: t("telemetry.temperature"),
      key: "temperature",
      width: 80,
      render: (_: unknown, gpu: GPU) => {
        const value = snapshotOf(gpu).temperatureC;
        return <span className="node-gpu-num">{value == null ? "—" : `${value.toFixed(0)}°C`}</span>;
      },
    },
    {
      title: t("telemetry.power"),
      key: "power",
      width: 88,
      // Too narrow a window drops this column; the expanded row keeps it.
      render: (_: unknown, gpu: GPU) => {
        const value = snapshotOf(gpu).powerWatts;
        return <span className="node-gpu-num">{value == null ? "—" : `${value.toFixed(0)} W`}</span>;
      },
    },
    {
      title: t("accelerators.column.health"),
      key: "health",
      width: 192,
      lines: 3,
      className: "node-gpu-health",
      render: (_: unknown, gpu: GPU) => (
        <div className="flex items-center flex-wrap gap-1">
          <GPUHealthTag gpu={gpu} />
          <CardSchedulingTag gpu={gpu} />
        </div>
      ),
    },
  ];
}

function GpuExtra({ node, gpu, snapshot, onUpdated }: { node: Node; gpu: GPU; snapshot: GpuSnapshot; onUpdated: (node: Node) => void }) {
  const { t } = useTranslation("nodes");
  const arch = gpu.arch_id || gpu.arch_family || "—";
  const power = snapshot.powerWatts == null ? "—" : `${snapshot.powerWatts.toFixed(0)} W`;
  return (
    <dl className="detail-extra">
      <div>
        <dt>{t("accelerators.column.architecture")}</dt>
        <dd>
          {gpu.vendor ? `${gpu.vendor} · ` : ""}
          {arch}
          {gpu.compute_capability ? ` (cc ${gpu.compute_capability})` : ""}
        </dd>
      </div>
      <div>
        <dt>NUMA</dt>
        <dd>{gpu.numa_node < 0 ? "—" : gpu.numa_node}</dd>
      </div>
      <div>
        <dt>{t("accelerators.field.pcie")}</dt>
        <dd>{gpu.pcie_bdf || "—"}</dd>
      </div>
      <div>
        <dt>{t("accelerators.column.partitioning")}</dt>
        <dd>
          {gpu.physical_function_bdf && t("accelerators.field.nativeVFParent", { parent: gpu.physical_function_bdf })}
          {gpu.partition_capabilities?.length ? (
            <div className="flex flex-col gap-0.5">
              {gpu.partition_capabilities.map((capability) => (
                <PartitionCapability key={capability.backend} capability={capability} compact />
              ))}
            </div>
          ) : (
            gpu.physical_function_bdf ? null : "—"
          )}
        </dd>
      </div>
      <div>
        <dt>{t("telemetry.power")}</dt>
        <dd>{gpu.power_limit_watts ? `${power} / ${gpu.power_limit_watts.toFixed(0)} W` : power}</dd>
      </div>
      <div>
        <dt>{t("accelerators.field.updatedAt")}</dt>
        <dd>{formatTime(snapshot.updatedAtMS, t("telemetry.notReported"))}</dd>
      </div>
      {(gpu.scheduling_actions?.length || (gpuOwned(gpu) && (!!gpu.runtime_refusal || !!gpu.scheduling_stopped || !!gpu.scheduling_hold))) ? (
        <div style={{ gridColumn: "1 / -1" }}>
          <dt>{t("accelerators.field.scheduling")}</dt>
          <dd>
            <CardSchedulingControl node={node} gpu={gpu} onUpdated={onUpdated} />
          </dd>
        </div>
      ) : null}
      <div style={{ gridColumn: "1 / -1" }}>
        <dt>{t("accelerators.field.uuid")}</dt>
        <dd>{gpu.uuid ? <span>{gpu.uuid} <CopyButton text={gpu.uuid} label={t("kubernetes:check.copy")} size="xs" /></span> : "—"}</dd>
      </div>
    </dl>
  );
}

// The node reports one capability per card. Entries the compact tags cannot
// tell apart (the per-card reason is not among them) are shown once with how
// many cards share them.
function sameCapabilities(capabilities: Capability[]) {
  const groups = new Map<string, { key: string; capability: Capability; count: number }>();
  for (const capability of capabilities) {
    const key = `${capability.backend}:${capability.status}:${capability.maturity ?? ""}:${capability.compatibility_notes?.length ? "notes" : ""}`;
    const group = groups.get(key);
    if (group) group.count += 1;
    else groups.set(key, { key, capability, count: 1 });
  }
  return [...groups.values()];
}
