import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useEvents } from "../../api";
import { computeContainerApi, type ComputeContainer } from "../../computeContainerApi";
import ResourceTable, { storedPageSize } from "../../components/resourceTable/ResourceTable";
import { useDetailParam } from "../../components/detail/useDetailParam";
import { manifestGrants, useConsoleActions } from "../../extensions/featureAccess";
import { usePagedList } from "../../pagedList";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { Segmented } from "../../ui-kit/Segmented";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { containerColumns } from "./containerColumns";
import { CONTAINER_STATES } from "./containerDisplay";
import ContainerDrawer from "./ContainerDrawer";
import CreateDialog from "./CreateDialog";
import StartRefusedDialog from "./StartRefusedDialog";
import { useContainerActions } from "./useContainerActions";

const TABLE_ID = "compute-containers";
export const CONTAINER_POLL_MS = 5000;

export default function ContainersTab({ createOpen, createImage, onCreateOpen, pollMs = CONTAINER_POLL_MS }: {
  createOpen: boolean;
  /** The image the create dialog starts with. */
  createImage: string;
  onCreateOpen: (open: boolean) => void;
  pollMs?: number;
}) {
  const { t } = useTranslation("computeContainers");
  const { manifest } = useConsoleActions();
  const canCreate = manifestGrants(manifest, "compute_containers.create");
  // Only an administrator sees other accounts' containers, so only there does "mine" narrow anything.
  const seesAll = manifestGrants(manifest, "compute_containers.manage_all");
  const detail = useDetailParam("detail");
  const [state, setState] = useState<string[]>([]);
  const [search, setSearch] = useState("");
  const [mine, setMine] = useState(false);
  const list = usePagedList(computeContainerApi.list, {
    filters: { q: search, state, extra: mine ? { mine: ["true"] } : {} },
    pageSize: storedPageSize(TABLE_ID, 20),
    intervalMs: pollMs,
  });
  const refresh = () => { void list.refresh(); };
  useEvents("compute_container", refresh);
  const actions = useContainerActions(refresh);
  const columns = containerColumns({
    t, actions, open: detail.open, stateFilter: state,
    states: CONTAINER_STATES.map((value) => ({ value, text: t(`state.${value}`) })),
  });
  const filtering = state.length > 0 || mine || search !== "";
  const created = (container: ComputeContainer) => {
    onCreateOpen(false);
    refresh();
    detail.open(container.id);
  };

  return (
    <>
      <ResourceTable<ComputeContainer>
        tableId={TABLE_ID}
        rowKey="id"
        columns={columns}
        data={list.data?.items ?? []}
        loading={list.loading}
        loadingRows={4}
        error={!list.loading && !list.data ? list.error : null}
        errorContent={<Notice tone="danger" role="alert" title={t("loadFailed")} action={<Button variant="secondary" onClick={() => void list.refetch()}>{t("retry")}</Button>}>{list.error?.message}</Notice>}
        search={{ label: t("list.search"), value: search, onChange: setSearch, emptyDescription: t("list.emptyFiltered") }}
        toolbar={seesAll ? <Segmented label={t("list.scope")} value={mine ? "mine" : "all"} onChange={(value) => setMine(value === "mine")} options={[{ value: "all", label: t("list.all") }, { value: "mine", label: t("list.mine") }]} /> : undefined}
        onRefresh={() => void list.refetch()}
        updatedAt={list.updatedAt}
        pagination={list.pagination}
        onFiltersChange={(next) => setState(next.state ?? [])}
        onRow={(row) => ({ onClick: () => detail.open(row.id) })}
        emptyDescription={t(filtering ? "list.emptyFiltered" : "list.empty")}
        emptyAction={canCreate && !filtering ? <Button variant="primary" leadingIcon={ConsoleIcon.add} onClick={() => onCreateOpen(true)}>{t("action.create")}</Button> : undefined}
      />
      <ContainerDrawer id={detail.id} actions={actions} pollMs={pollMs} onOpen={detail.open} onClose={() => detail.open(null)} onChanged={refresh} />
      <StartRefusedDialog actions={actions} />
      {canCreate && <CreateDialog open={createOpen} image={createImage} onClose={() => onCreateOpen(false)} onCreated={created} />}
    </>
  );
}
