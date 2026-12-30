import { useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { computeContainerApi, type ComputeContainer, type NetworkMode } from "../../computeContainerApi";
import { Button } from "../../components/ui/button";
import { Facts } from "../../ui-kit/Facts";
import { message } from "../../ui-kit/feedback";
import FormDialog from "./FormDialog";
import ReachFields, { lines, NETWORK_MODES, type ReachValues } from "./ReachFields";

/** What the container reaches; an administrator of the site can give it a setting of its own. */
export default function ContainerNetwork({ container, onChanged }: { container: ComputeContainer; onChanged: () => void }) {
  const { t } = useTranslation("computeContainers");
  const [editing, setEditing] = useState(false);
  const { mode, allow_networks: allow, deny_networks: deny } = container.network;
  const list = (key: "allow" | "deny", networks: string[]) => (networks.length ? [{ key, label: t(`reach.${key}`), value: networks.join(", "), wide: true }] : []);
  return (
    <section aria-label={t("reach.title")} className="flex flex-col gap-2">
      <Facts title={t("reach.title")} items={[
        { key: "mode", label: t("reach.mode"), value: t(`reach.modes.${mode}`), wide: true },
        ...list("allow", allow),
        ...(mode === "allowlist" ? [] : list("deny", deny)),
      ]} />
      {container.actions.includes("edit_network") && <div><Button variant="secondary" size="sm" onClick={() => setEditing(true)}>{t("reach.edit")}</Button></div>}
      {editing && <EditNetworkDialog container={container} onClose={() => setEditing(false)} onDone={onChanged} />}
    </section>
  );
}

const MODES = ["site", ...NETWORK_MODES] as const;

function EditNetworkDialog({ container, onClose, onDone }: { container: ComputeContainer; onClose: () => void; onDone: () => void }) {
  const { t } = useTranslation("computeContainers");
  const { mode, allow_networks: allow, deny_networks: deny } = container.network;
  const form = useForm<ReachValues<NetworkMode>>({ shouldFocusError: false, defaultValues: { mode, allow: allow.join("\n"), deny: deny.join("\n") } });
  return (
    <FormDialog title={t("reach.edit")} submitLabel={t("reach.save")} form={form} onClose={onClose} onSubmit={async (values) => {
      const own = values.mode !== "site";
      await computeContainerApi.setNetwork(container.id, { mode: values.mode, allow_networks: own ? lines(values.allow) : [], deny_networks: own ? lines(values.deny) : [] });
      message.success(t("reach.saved"));
      onDone();
    }}>
      <ReachFields form={form} modes={MODES} />
      <p className="text-label text-fg-muted">{t("reach.editHelp")}</p>
    </FormDialog>
  );
}
