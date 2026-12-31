import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";
import PageHeader from "../../components/PageHeader";
import { Button } from "../../components/ui/button";
import { manifestGrants, useConsoleActions } from "../../extensions/featureAccess";
import { PageActionsSlot } from "../../extensions/pageActions";
import { FeatureSlot, usePageTabs } from "../../extensions/shell";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { TabItem, TabPanel, Tabs, TabsList } from "../../ui-kit/Tabs";
import ContainersTab from "./ContainersTab";
import ImagesTab from "./ImagesTab";
import SSHKeysTab from "./SSHKeysTab";
import VolumesTab from "./VolumesTab";

// Compute containers: the containers, their data volumes, the images saved from
// them and the SSH keys that log in to them, and the tabs of extensions. ?tab= names the tab, ?detail= the container whose drawer is open.
export default function ComputeContainersPage({ pollMs }: { pollMs?: number }) {
  const { t } = useTranslation("computeContainers");
  const { manifest } = useConsoleActions();
  const [params, setParams] = useSearchParams();
  const [creating, setCreating] = useState<"container" | "volume" | "key" | null>(null);
  const [image, setImage] = useState("");
  const canCreate = manifestGrants(manifest, "compute_containers.create");
  const canKeys = manifestGrants(manifest, "ssh_keys.manage");
  const tabs = usePageTabs("/compute-containers", [
    { key: "containers", label: t("tabs.containers") }, { key: "volumes", label: t("tabs.volumes") }, { key: "images", label: t("tabs.images") },
    ...(canKeys ? [{ key: "keys", label: t("tabs.sshKeys") }] : []),
  ]);
  const { t: tExtension } = useTranslation();
  const [actions, setActions] = useState<HTMLElement | null>(null);
  const asked = params.get("tab");
  const open = tabs.find((item) => item.key === asked) ?? tabs[0];
  const tab = open.key;
  const change = (next: string) => {
    setCreating(null);
    setParams(next === "containers" ? {} : { tab: next });
  };
  const createFrom = (from: string) => {
    change("containers");
    setImage(from);
    setCreating("container");
  };
  const own = "label" in open;
  const add = tab === "keys"
    ? { label: t("keys.add"), open: () => setCreating("key"), shown: canKeys }
    : tab === "volumes"
      ? { label: t("volumes.create"), open: () => setCreating("volume"), shown: canCreate }
      : { label: t("action.create"), open: () => createFrom(""), shown: canCreate && tab === "containers" };
  const closer = (open: boolean, kind: "container" | "volume" | "key") => setCreating(open ? kind : null);

  return (
    <>
      <PageHeader title={t("page.title")} description={t("page.description")}
        extra={!own ? <div ref={setActions} className="flex flex-wrap gap-2" /> : add.shown ? <Button variant="primary" leadingIcon={ConsoleIcon.add} onClick={add.open}>{add.label}</Button> : undefined} />
      <Tabs value={tab} onValueChange={change} variant="underline">
        <TabsList activationMode="manual" aria-label={t("page.title")} className="mx-0 my-0">
          {tabs.map((item) => <TabItem key={item.key} value={item.key} label={"label" in item ? item.label : tExtension(item.labelKey as never)} />)}
        </TabsList>
        <TabPanel value="containers" className="pt-4">
          <ContainersTab createOpen={creating === "container"} createImage={image} onCreateOpen={(open) => { setImage(""); closer(open, "container"); }} pollMs={pollMs} />
        </TabPanel>
        <TabPanel value="volumes" className="pt-4">
          <VolumesTab createOpen={creating === "volume"} onCreateOpen={(open) => closer(open, "volume")} canCreate={canCreate} pollMs={pollMs} />
        </TabPanel>
        <TabPanel value="images" className="pt-4">
          <ImagesTab canCreate={canCreate} onCreateFrom={createFrom} pollMs={pollMs} />
        </TabPanel>
        {canKeys && (
          <TabPanel value="keys" className="pt-4">
            <SSHKeysTab addOpen={creating === "key"} onAddOpen={(open) => closer(open, "key")} />
          </TabPanel>
        )}
        {!("label" in open) && (
          <TabPanel value={open.key} className="pt-4">
            <PageActionsSlot.Provider value={actions}>
              <FeatureSlot availability={open.availability} component={open.extension.component} locked={open.extension.locked} />
            </PageActionsSlot.Provider>
          </TabPanel>
        )}
      </Tabs>
    </>
  );
}
