import { useForm } from "react-hook-form";
import { z } from "zod";
import { zodResolver } from "@hookform/resolvers/zod";
import { useTranslation } from "react-i18next";
import { computeContainerApi } from "../../computeContainerApi";
import { Input } from "../../components/ui/input";
import { FormField } from "../../ui-kit/form/FormField";
import FormDialog from "./FormDialog";

export default function SaveImageDialog({ id, onClose, onDone }: { id: string; onClose: () => void; onDone: () => void }) {
  const { t } = useTranslation("computeContainers");
  const schema = z.object({ name: z.string().trim().min(1, t("create.nameRequired")) });
  const form = useForm<z.infer<typeof schema>>({ resolver: zodResolver(schema), shouldFocusError: false, defaultValues: { name: "" } });
  return (
    <FormDialog title={t("save.title")} submitLabel={t("save.submit")} form={form} onClose={onClose} onSubmit={async ({ name }) => {
      await computeContainerApi.saveImage(id, name);
      onDone();
    }}>
      <FormField control={form.control} name="name" label={t("save.name")} description={t("create.nameRule")} required>
        {(binding) => <Input {...binding} />}
      </FormField>
    </FormDialog>
  );
}
