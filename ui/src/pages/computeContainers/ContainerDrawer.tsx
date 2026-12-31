import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useEvents, usePolling } from "../../api";
import { computeContainerApi, type ComputeContainer, type ComputeContainerOffers } from "../../computeContainerApi";
import DetailDrawer from "../../components/detail/DetailDrawer";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import ContainerAccess from "./ContainerAccess";
import { PrivilegedBadge, StateBadge } from "./containerDisplay";
import ContainerFacts from "./ContainerFacts";
import ContainerLogs from "./ContainerLogs";
import ContainerNetwork from "./ContainerNetwork";
import ContainerNotices from "./ContainerNotices";
import ContainerPorts from "./ContainerPorts";
import DrawerActions from "./DrawerActions";
import KeepDialog from "./KeepDialog";
import MoveDialog from "./MoveDialog";
import SaveImageDialog from "./SaveImageDialog";
import StartDialog from "./StartDialog";
import type { ContainerActions } from "./useContainerActions";

export default function ContainerDrawer({ id, actions, pollMs, onOpen, onClose, onChanged }: {
  id: string | null;
  actions: ContainerActions;
  pollMs: number;
  onOpen: (id: string) => void;
  onClose: () => void;
  onChanged: () => void;
}) {
  const { t } = useTranslation("computeContainers");
  const [dialog, setDialog] = useState<"start" | "keep" | "save" | "move" | null>(null);
  const detail = usePolling<ComputeContainer | null>(() => (id ? computeContainerApi.get(id) : Promise.resolve(null)), id ? pollMs : 0, [id]);
  useEvents("compute_container", () => { if (id) void detail.refresh(); });
  // What the site allows, for the start, port and keep forms; without it they are not shown.
  const site = usePolling<ComputeContainerOffers | null>(() => (id ? computeContainerApi.offers() : Promise.resolve(null)), 0, [id]).data;
  // A start or stop made from here or from the list changes this container.
  const container = detail.data && detail.data.id === id ? detail.data : null;
  const changed = () => { void detail.refresh(); onChanged(); };
  const [pending, setPending] = useState(actions.pending);
  if (pending !== actions.pending) {
    setPending(actions.pending);
    if (actions.pending === null && id) void detail.refresh();
  }

  let body = null;
  if (id && !container && detail.error) {
    body = <Notice tone="danger" role="alert" title={t("drawer.loadFailed")} action={<Button variant="secondary" onClick={() => void detail.refetch()}>{t("retry")}</Button>}>{detail.error.message}</Notice>;
  } else if (id && !container) {
    body = <Spinner label={t("drawer.loading")} />;
  }

  const overview = container && (
    <div className="flex min-w-0 flex-col gap-5">
      <ContainerNotices container={container} onKeep={() => setDialog("keep")} />
      <DrawerActions container={container} actions={actions} onStartWith={site && !container.privileged ? () => setDialog("start") : undefined} onKeep={() => setDialog("keep")} onSave={() => setDialog("save")} onMove={site ? () => setDialog("move") : undefined} onDeleted={onClose} />
      <ContainerAccess container={container} onChanged={changed} />
      {site && <ContainerPorts container={container} publicPorts={site.public_ports} onChanged={changed} />}
      <ContainerNetwork container={container} onChanged={changed} />
      <ContainerFacts container={container} />
    </div>
  );

  return (
    <DetailDrawer
      key={id ?? ""}
      open={!!id}
      onClose={onClose}
      title={container ? t("drawer.title", { name: container.name }) : t("tabs.containers")}
      subtitle={container ? <span className="inline-flex items-center gap-2"><StateBadge state={container.state} />{container.privileged && <PrivilegedBadge />}</span> : undefined}
      tabs={container ? [
        { key: "overview", label: t("drawer.overview"), children: overview },
        ...(container.actions.includes("logs") ? [{ key: "logs", label: t("drawer.logs"), children: <ContainerLogs id={container.id} /> }] : []),
      ] : undefined}
    >
      {body}
      {container && site && dialog === "start" && <StartDialog container={container} site={site} actions={actions} onClose={() => setDialog(null)} />}
      {container && site && dialog === "keep" && <KeepDialog id={container.id} maxHours={site.max_keep_hours} onClose={() => setDialog(null)} onDone={changed} />}
      {container && site && dialog === "move" && <MoveDialog container={container} site={site} onClose={() => setDialog(null)} onDone={(moved) => { changed(); onOpen(moved.id); }} />}
      {container && dialog === "save" && <SaveImageDialog id={container.id} onClose={() => setDialog(null)} onDone={changed} />}
    </DetailDrawer>
  );
}
