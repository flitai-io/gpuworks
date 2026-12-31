import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { useTranslation } from "react-i18next";
import type { ComputeContainer, ComputeContainerOffers } from "../../computeContainerApi";
import { createSchema, startDefaults, startRequest, type CreateValues } from "./createForm";
import FormDialog from "./FormDialog";
import GpuFields from "./GpuFields";
import type { ContainerActions } from "./useContainerActions";

/** Starts a stopped container with other cards, CPU or memory than before. */
export default function StartDialog({ container, site, actions, onClose }: {
  container: ComputeContainer;
  site: ComputeContainerOffers;
  actions: ContainerActions;
  onClose: () => void;
}) {
  const { t } = useTranslation("computeContainers");
  const form = useForm<CreateValues>({ resolver: zodResolver(createSchema(t, false)), shouldFocusError: false, defaultValues: startDefaults(container, site.items) });
  return (
    <FormDialog title={t("start.title", { name: container.name })} submitLabel={t("action.start")} form={form} onClose={onClose}
      onSubmit={(values) => actions.tryStart(container, startRequest(values, site.items))}>
      <GpuFields form={form} site={site} />
    </FormDialog>
  );
}
