import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Facts, type Fact } from "../../ui-kit/Facts";
import { storageTypeInfo, type Storage, type StorageTarget } from "../../storageTypes";
import { storageTypeLabel } from "../../storageDisplay";
import { formatBytes } from "../../format";
import DetailSection from "../../components/detail/DetailSection";
import StorageCapacity from "./StorageCapacity";
import StorageControlPlanes from "./StorageControlPlanes";
import StorageTags from "./StorageTags";
import { nodeRowName } from "../../nodeDisplay";
import { StorageResourceLink } from "./storageLinks";

function Path({ value, fallback }: { value?: string; fallback: string }) {
  return value ? <code className="font-mono">{value}</code> : <span className="text-fg-muted">{fallback}</span>;
}

/** One entry of the applies-to list: a label, or a node with the settings that differ on it. */
function TargetLine({ target }: { target: StorageTarget }) {
  const { t } = useTranslation("storage");
  if (target.label_key) {
    return (
      <li className="flex flex-wrap items-center gap-1.5">
        <Badge size="sm">{t("overview.targetLabel")}</Badge>
        <code className="font-mono">{`${target.label_key}=${target.label_value ?? ""}`}</code>
      </li>
    );
  }
  const overrides = [
    target.path && t("overview.overridePath", { path: target.path }),
    target.cache_path && t("overview.overrideCachePath", { path: target.cache_path }),
    target.cache_max_bytes != null ? t("overview.overrideCacheMax", { size: target.cache_max_bytes === 0 ? t("overview.cacheUnlimited") : formatBytes(target.cache_max_bytes) }) : "",
    target.existing && t("overview.overrideExisting"),
  ].filter(Boolean);
  return (
    <li className="flex flex-wrap items-center gap-1.5">
      <Badge size="sm">{t("overview.targetNode")}</Badge>
      <span>{nodeRowName(target)}</span>
      {overrides.length > 0 && <span className="text-fg-muted"> · {overrides.join(" · ")}</span>}
    </li>
  );
}

/** Capacity of a local storage: it is each node's own disk, so only the spread is summarised here. */
function LocalCapacity({ storage, onShowNodes }: { storage: Storage; onShowNodes: () => void }) {
  const { t } = useTranslation("storage");
  const reporting = (storage.nodes.all ?? []).filter((n) => n.total_bytes);
  const least = reporting.reduce<typeof reporting[number] | null>((m, n) => (!m || (n.available_bytes ?? 0) < (m.available_bytes ?? 0) ? n : m), null);
  const most = reporting.reduce<typeof reporting[number] | null>((m, n) => (!m || (n.available_bytes ?? 0) > (m.available_bytes ?? 0) ? n : m), null);
  return (
    <div className="flex flex-col items-start gap-1">
      <span className="text-fg-muted">{t("capacity.perNode")}</span>
      {least && most
        ? <span>{t("overview.freeSpread", { min: formatBytes(least.available_bytes ?? 0), minNode: nodeRowName(least), max: formatBytes(most.available_bytes ?? 0), maxNode: nodeRowName(most) })}</span>
        : <span className="text-fg-muted">{t("capacity.unknown")}</span>}
      <Button variant="link" size="sm" onClick={onShowNodes}>{t("overview.showNodes")}</Button>
    </div>
  );
}

/** Configuration, capacity, who else uses it and the deployments that use it. */
export default function StorageOverviewTab({ storage, onShowNodes }: { storage: Storage; onShowNodes: () => void }) {
  const { t } = useTranslation("storage");
  const shared = storageTypeInfo(storage.type).shared;
  const nfs = storageTypeInfo(storage.type).nfs;
  const configFacts: Fact[] = [
    { key: "type", label: t("overview.type"), value: storageTypeLabel(t, storage.type) },
    {
      key: "state",
      label: t("overview.state"),
      value: (
        <span className="inline-flex flex-wrap items-center gap-1">
          <span>{t(storage.enabled ? "overview.enabled" : "overview.disabled")}</span>
          <StorageTags storage={storage} />
        </span>
      ),
    },
    ...(nfs ? [{ key: "export", label: t("overview.export"), value: <code className="font-mono">{storage.export}</code> }] : []),
    { key: "path", label: t(nfs ? "overview.mountPoint" : "overview.path"), value: <Path value={storage.path} fallback="—" /> },
    ...(nfs ? [{ key: "mountOptions", label: t("overview.mountOptions"), value: <Path value={storage.mount_options} fallback="—" /> }] : []),
    ...(storageTypeInfo(storage.type).cache ? [
      { key: "cachePath", label: t("overview.cachePath"), value: <Path value={storage.cache_path} fallback="—" /> },
      { key: "cacheMax", label: t("overview.cacheMax"), value: storage.cache_max_bytes ? formatBytes(storage.cache_max_bytes) : t("overview.cacheUnlimited") },
    ] : []),
    {
      key: "scope",
      label: t("overview.scope"),
      value: (
        <div>
          <span>{t(storage.all_nodes ? "scope.all" : "overview.scopeChosen")}</span>
          {storage.targets.length > 0 && <ul className="storage-target-list">{storage.targets.map((x, i) => <TargetLine key={`${x.node_uuid ?? x.label_key}-${i}`} target={x} />)}</ul>}
        </div>
      ),
    },
  ];
  return (
    <>
      <DetailSection title={t("overview.config")}>
        <Facts columns={1} items={configFacts} />
      </DetailSection>
      <DetailSection title={t("overview.capacity")}>
        {shared ? (
          <div className="flex flex-col gap-1">
            <StorageCapacity total={storage.total_bytes} available={storage.available_bytes} label={t("overview.capacity")} />
            <span className="text-fg-muted">{t("capacity.once")}</span>
          </div>
        ) : <LocalCapacity storage={storage} onShowNodes={onShowNodes} />}
      </DetailSection>
      {shared && (
        <DetailSection title={t("overview.controlPlanes")}>
          {/* Heartbeats are files on the storage: one this gpuworks cannot
              write carries none of its own and is never deleted from here. */}
          {storage.writable && storage.enabled
            ? <StorageControlPlanes storageId={storage.id} />
            : <span className="text-fg-muted">{t("controlPlanes.readOnly")}</span>}
        </DetailSection>
      )}
      <DetailSection title={t("overview.deployments")}>
        {storage.deployment_ids.length > 0
          ? <span className="inline-flex flex-wrap gap-2">{storage.deployment_ids.map((id) => <StorageResourceLink action="deployments.read" key={id} to={`/deployments?deployment=${id}`}>#{id}</StorageResourceLink>)}</span>
          : <span className="text-fg-muted">{t("overview.noDeployments")}</span>}
      </DetailSection>
    </>
  );
}
