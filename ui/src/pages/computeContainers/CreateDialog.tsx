import { useRef } from "react";
import { useTranslation } from "react-i18next";
import { computeContainerApi, type ComputeContainer, type StartOption } from "../../computeContainerApi";
import { message } from "../../ui-kit/feedback";
import ComputeContainerForm from "./ComputeContainerForm";
import StartOptionButtons from "./StartOptionButtons";
import { applyStartOption, startOptionsOf } from "./startOptions";

export default function CreateDialog({ open, image, onClose, onCreated }: { open: boolean; image: string; onClose: () => void; onCreated: (container: ComputeContainer) => void }) {
  const { t } = useTranslation("computeContainers");
  // The way on that was chosen, for the one request it sends.
  const option = useRef<StartOption | null>(null);
  if (!open) return null;
  return (
    <ComputeContainerForm title={t("create.title")} submitLabel={t("create.submit")} image={image} onClose={onClose}
      submit={async (request) => {
        const chosen = option.current;
        option.current = null;
        const container = await computeContainerApi.create(chosen ? applyStartOption(request, chosen) : request);
        message.success(t("create.created", { name: container.name }));
        onCreated(container);
      }}
      waysOn={(cause, again, submitting) => {
        const options = startOptionsOf(cause);
        return options.length > 0 && <StartOptionButtons options={options} disabled={submitting} onChoose={(chosen) => { option.current = chosen; again(); }} />;
      }} />
  );
}
