import { useTranslation } from "react-i18next";
import type { ComputeContainer } from "../../computeContainerApi";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Facts, type Fact } from "../../ui-kit/Facts";
import { formatBytes } from "../../format";
import { formatTime } from "../../i18n/datetime";
import { cardsText, codeText, resourcesText } from "./containerDisplay";
import { usageText } from "./volumeDisplay";

const SNAPSHOT_KEY: Record<string, "drawer.snapshotRunning" | "drawer.snapshotSucceeded" | "drawer.snapshotFailed"> = {
  running: "drawer.snapshotRunning", succeeded: "drawer.snapshotSucceeded", failed: "drawer.snapshotFailed",
};

export default function ContainerFacts({ container }: { container: ComputeContainer }) {
  const { t } = useTranslation("computeContainers");
  const { t: tCommon } = useTranslation("common");
  const c = container;
  const time = (key: string, label: string, value: string | null): Fact[] => (value ? [{ key, label, value: formatTime(value) }] : []);
  const facts: Fact[] = [
    { key: "cards", label: t("columns.cards"), value: [cardsText(t, c.gpu), c.gpu.indexes.length ? t("cards.indexes", { list: c.gpu.indexes.join(", ") }) : ""].filter(Boolean).join(" · ") },
    ...(c.memory_bytes > 0 ? [{ key: "resources", label: t("drawer.resources"), value: resourcesText(t, c.cpu_millis, c.memory_bytes) }] : []),
    { key: "node", label: t("drawer.node"), value: c.limits_hidden ? (
      <span className="inline-flex items-center gap-1.5">{c.node}<HelpTip tone="warning" label={t("drawer.limitsHidden")} content={t(c.limits_hidden === "cpu" ? "drawer.limitsHiddenCPU" : "drawer.limitsHiddenAll")} /></span>
    ) : c.node || "—" },
    { key: "owner", label: t("columns.owner"), value: c.owner },
    { key: "image", label: t("columns.image"), value: c.image, wide: true },
    ...(c.system_disk_bytes != null ? [{ key: "disk", label: t("drawer.systemDisk"), value: formatBytes(c.system_disk_bytes) }] : []),
    ...time("created", t("columns.created"), c.created_at),
    ...time("started", t("drawer.started"), c.started_at),
    ...time("stopped", t("drawer.stopped"), c.stopped_at),
    ...time("idle", t("drawer.idleSince"), c.idle_since),
    ...time("idle-stop", t("drawer.idleStopAt"), c.idle_stop_at),
  ];
  const volume = c.volume;
  const storage: Fact[] = [
    { key: "volume", label: t("tabs.volumes"), value: volume ? `${volume.name} · ${volume.storage} · ${usageText(t, volume)}` : t("drawer.noVolume"), wide: true },
    ...c.mounts.map((mount) => ({ key: mount.target, label: t(mount.kind === "model" ? "drawer.kindModel" : "drawer.kindShared"), value: t("drawer.mount", { target: mount.target }), wide: true })),
  ];
  const snapshot = c.snapshot;

  return (
    <>
      <section aria-label={t("drawer.facts")}><Facts title={t("drawer.facts")} columns={2} items={facts} /></section>
      <section aria-label={t("drawer.volume")}><Facts title={t("drawer.volume")} items={storage} /></section>
      {snapshot && (
        <section aria-label={t("drawer.snapshot")}>
          <Facts title={t("drawer.snapshot")} items={[
            { key: "name", label: t("columns.name"), value: snapshot.name },
            { key: "state", label: t("columns.state"), value: SNAPSHOT_KEY[snapshot.state] ? t(SNAPSHOT_KEY[snapshot.state]) : snapshot.state },
            ...(snapshot.code ? [{ key: "code", label: t("drawer.snapshotFailed"), value: codeText(tCommon, snapshot.code, snapshot.message), wide: true }] : []),
            ...(snapshot.size_bytes > 0 ? [{ key: "size", label: t("drawer.size"), value: formatBytes(snapshot.size_bytes) }] : []),
          ]} />
        </section>
      )}
    </>
  );
}
