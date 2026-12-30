import type { UseFormReturn } from "react-hook-form";
import { useTranslation } from "react-i18next";
import type { ImageCatalogEntry } from "../../api";
import type { OfficialImage } from "../../computeContainerApi";
import { FormField } from "../../ui-kit/form/FormField";
import { PasswordInput } from "../../ui-kit/PasswordInput";
import { SuggestInput } from "../../ui-kit/SuggestInput";
import { officialImage, type CreateValues } from "./createForm";
import { emptyPort } from "./PortFields";

/** The image, and for an official one with a web interface its port and password. */
export default function ImageFields({ form, official, catalog, publicPorts }: {
  form: UseFormReturn<CreateValues>;
  official: OfficialImage[];
  catalog: ImageCatalogEntry[];
  publicPorts: boolean;
}) {
  const { t, i18n } = useTranslation("computeContainers");
  const web = officialImage(official, form.watch("image"))?.web_port;
  const title = ({ id, image }: OfficialImage) => (i18n.exists(`computeContainers:create.official.${id}`) ? t(`create.official.${id}` as "create.official.ssh") : image);

  // The official images first, then the user's own saved ones.
  const options = [
    ...official.map((item) => ({ value: item.image, label: title(item) })),
    ...[...catalog]
      .sort((a, b) => Number(b.purpose === "compute_container") - Number(a.purpose === "compute_container"))
      .map((image) => ({ value: image.image_ref })),
  ];

  const change = (next: string) => {
    const from = web;
    const chosen = officialImage(official, next);
    form.setValue("image", next, { shouldDirty: true, shouldValidate: form.formState.isSubmitted });
    if (chosen?.web_port === from) return;
    form.setValue("launch", chosen?.run_program ? "command" : "none");
    // The port that came with the image before goes with it.
    const ports = form.getValues("ports").filter((port) => port.port !== from);
    if (chosen?.web_port && !ports.some((port) => port.port === chosen.web_port)) {
      ports.unshift({ ...emptyPort(publicPorts), port: chosen.web_port, name: title(chosen) });
    }
    form.setValue("ports", ports);
  };

  return (
    <>
      <FormField control={form.control} name="image" label={t("create.image")} required>
        {(binding) => <SuggestInput {...binding} onChange={change} options={options} />}
      </FormField>
      {web !== undefined && (
        <FormField control={form.control} name="webPassword" label={t("create.webPassword")} description={t("create.webPasswordHelp")}>
          {(binding) => <PasswordInput {...binding} autoComplete="new-password" />}
        </FormField>
      )}
    </>
  );
}
