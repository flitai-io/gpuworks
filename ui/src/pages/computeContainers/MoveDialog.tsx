import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { useTranslation } from "react-i18next";
import { computeContainerApi, type ComputeContainer, type ComputeContainerOffers } from "../../computeContainerApi";
import { Input } from "../../components/ui/input";
import { FormField } from "../../ui-kit/form/FormField";
import { moveSchema, elsewhere, moveRequest, startDefaults, type CreateValues } from "./createForm";
import FormDialog from "./FormDialog";
import GpuFields from "./GpuFields";
import MachineFields from "./MachineFields";

/** Makes a container like a stopped one on another node, with copies of its files. */
export default function MoveDialog({ container, site, onClose, onDone }: {
  container: ComputeContainer;
  site: ComputeContainerOffers;
  onClose: () => void;
  onDone: (moved: ComputeContainer) => void;
}) {
  const { t } = useTranslation("computeContainers");
  const offered = container.privileged ? site.privileged?.items ?? [] : site.items;
  const others = elsewhere(offered, container.node_uuid);
  const form = useForm<CreateValues>({ resolver: zodResolver(moveSchema(t)), shouldFocusError: false, defaultValues: { ...startDefaults(container, offered), name: "" } });
  return (
    <FormDialog title={t("move.title", { name: container.name })} submitLabel={t("move.submit")} form={form} onClose={onClose}
      onSubmit={async (values) => onDone(await computeContainerApi.move(container.id, moveRequest(values, others)))}>
      <p className="m-0 text-fg-muted">{t(container.volume ? (container.volume.shared ? "move.bodyShared" : "move.bodyVolume") : "move.body")}</p>
      {container.privileged ? <MachineFields form={form} items={others} usable={site.privileged?.usable_nodes ?? 0} /> : <GpuFields form={form} site={{ ...site, items: others }} pickCards={false} />}
      <FormField control={form.control} name="name" label={t("move.name")} description={t("create.nameRule")}>
        {(binding) => <Input {...binding} placeholder={t("move.namePlaceholder")} />}
      </FormField>
    </FormDialog>
  );
}
