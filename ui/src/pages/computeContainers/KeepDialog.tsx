import { useForm } from "react-hook-form";
import { z } from "zod";
import { zodResolver } from "@hookform/resolvers/zod";
import { useTranslation } from "react-i18next";
import { computeContainerApi } from "../../computeContainerApi";
import { FormField } from "../../ui-kit/form/FormField";
import { NumberInput } from "../../ui-kit/NumberInput";
import { message } from "../../ui-kit/feedback";
import FormDialog from "./FormDialog";

/** Puts the idle stop off, by at most what the site allows. */
export default function KeepDialog({ id, maxHours, onClose, onDone }: { id: string; maxHours: number; onClose: () => void; onDone: () => void }) {
  const { t } = useTranslation("computeContainers");
  const schema = z.object({ hours: z.number({ error: t("keep.hoursRequired") }).int().min(1, t("keep.hoursRequired")) });
  const form = useForm<z.infer<typeof schema>>({ resolver: zodResolver(schema), shouldFocusError: false });
  return (
    <FormDialog title={t("keep.title")} submitLabel={t("action.keep")} form={form} onClose={onClose} onSubmit={async ({ hours }) => {
      await computeContainerApi.keep(id, hours);
      message.success(t("keep.done"));
      onDone();
    }}>
      <FormField control={form.control} name="hours" label={t("keep.hours")} description={t("keep.hoursMax", { count: maxHours })} required>
        {(binding) => <NumberInput {...binding} min={1} max={maxHours} precision={0} value={binding.value ?? null} onChange={(value) => binding.onChange(value ?? undefined)} />}
      </FormField>
    </FormDialog>
  );
}
