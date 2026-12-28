import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import type { BoardGPU, BoardNode, BoardOccupant } from "../../schedulingApi";
import EmptyState from "../../components/EmptyState";
import { Badge } from "../../components/ui/badge";
import { formatBytes } from "../../format";
import { Notice } from "../../ui-kit/Notice";

// Legend explains the three parts of every GPU bar once for the whole board.
export function Legend() {
  const { t } = useTranslation("scheduling");
  return (
    <ul className="scheduling-legend" aria-label={t("nodes.legend.title")}>
      {(["awake", "sleeping", "free"] as const).map((part) => (
        <li key={part}>
          <span className={`scheduling-swatch is-${part}`} aria-hidden="true" />
          {t(`nodes.legend.${part}`)}
        </li>
      ))}
    </ul>
  );
}

// NodeList is one page of nodes, each with its GPUs drawn as who holds the
// card's memory.
export function NodeList({ nodes }: { nodes: BoardNode[] }) {
  return (
    <div className="scheduling-nodes">
      {nodes.map((node) => <NodeCard key={node.uuid} node={node} />)}
    </div>
  );
}

function NodeCard({ node }: { node: BoardNode }) {
  const { t } = useTranslation("scheduling");
  return (
    <section className="scheduling-node" aria-label={node.name}>
      <div className="flex items-center gap-2">
        <strong className="font-semibold">{node.name}</strong>
        <Badge size="sm" color={node.online ? "green" : "gray"}>{t(node.online ? "nodes.online" : "nodes.offline")}</Badge>
      </div>
      {node.gpus.length === 0 && <EmptyState compact description={t("nodes.noGpus")} />}
      {node.gpus.map((gpu) => <GpuRow key={gpu.index} node={node} gpu={gpu} />)}
    </section>
  );
}

/** The badge colour of a card state; a state the page does not know is plain. */
const STATE_COLORS = {
  awake: "blue", asleep: "purple", free: "green", compute_container: "amber", held_outside: "orange", unhealthy: "red", offline: "gray",
} as const;

function GpuRow({ node, gpu }: { node: BoardNode; gpu: BoardGPU }) {
  const { t } = useTranslation("scheduling");
  const total = Math.max(gpu.memory_bytes, 1);
  const part = (bytes: number) => `${Math.min(100, Math.max(0, (bytes / total) * 100))}%`;
  const size = (bytes: number) => formatBytes(bytes);
  return (
    <div className="scheduling-gpu">
      <div className="scheduling-gpu-head">
        <div className="flex items-center gap-1.5">
          <span>{t("nodes.gpuLabel", { index: gpu.index, name: gpu.name })}</span>
          {/* The server's state of the card, the one its heatmap cell shows. */}
          <Badge size="sm" className={`scheduling-gpu-state is-${gpu.state}`} color={STATE_COLORS[gpu.state as keyof typeof STATE_COLORS]}>{t(`states.${gpu.state}`)}</Badge>
        </div>
        <span className="scheduling-num text-fg-muted">
          {t("nodes.figures", { awake: size(gpu.awake_bytes), sleeping: size(gpu.sleeping_bytes), free: size(gpu.free_bytes), total: size(gpu.memory_bytes) })}
        </span>
      </div>
      <div
        className="scheduling-bar"
        role="img"
        aria-label={t("nodes.barAria", { node: node.name, index: gpu.index, awake: size(gpu.awake_bytes), sleeping: size(gpu.sleeping_bytes), free: size(gpu.free_bytes), total: size(gpu.memory_bytes) })}
      >
        <span className="is-awake" style={{ width: part(gpu.awake_bytes) }} />
        <span className="is-sleeping" style={{ width: part(gpu.sleeping_bytes) }} />
        <span className="is-free" style={{ width: part(gpu.free_bytes) }} />
      </div>
      {gpu.held_outside && (
        <Notice tone="warning" className="scheduling-held" title={t("nodes.heldOutside")}>{t("nodes.heldOutsideHint")}</Notice>
      )}
      {gpu.occupants.length > 0 && (
        <div className="scheduling-occupants flex flex-wrap gap-1">
          {gpu.occupants.map((occupant) => <OccupantChip key={occupant.instance} occupant={occupant} />)}
        </div>
      )}
    </div>
  );
}

// OccupantChip names one instance on a card: its deployment (a link) and the
// yield policy it shares the card at, whether
// it is awake or asleep, and the memory it holds - the claim while awake, the
// residue while asleep.
function OccupantChip({ occupant }: { occupant: BoardOccupant }) {
  const { t } = useTranslation("scheduling");
  const { t: tDeploy } = useTranslation("deployments");
  const asleep = occupant.state === "asleep";
  return (
    <Badge size="sm" className={`scheduling-occupant${asleep ? " is-asleep" : ""}`} color={asleep ? "purple" : "blue"}>
      <Link to={`/deployments?deployment=${occupant.deployment_id}`}>{occupant.deployment}</Link>
      <span className="scheduling-level">{t("nodes.occupant.level", { level: tDeploy(`yieldPolicy.policy.name.${occupant.yield_policy ?? "never"}`) })}</span>
      <span className="scheduling-num">
        {" · "}
        {asleep
          ? t("nodes.occupant.asleep", { level: occupant.sleep_level ?? "", residue: formatBytes(occupant.residue_bytes ?? 0) })
          : t("nodes.occupant.awake", { claim: formatBytes(occupant.claim_bytes) })}
      </span>
    </Badge>
  );
}
