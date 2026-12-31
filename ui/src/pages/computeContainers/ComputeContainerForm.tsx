import { useEffect, useRef, useState, type ReactNode } from "react";
import { useForm, useWatch } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { useTranslation } from "react-i18next";
import { apiErrorText } from "../../apiError";
import type { ComputeContainerCreateRequest, SSHKey } from "../../computeContainerApi";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { FormField } from "../../ui-kit/form/FormField";
import { formSubmit } from "../../ui-kit/form/submit";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { createDefaults, createRequest, createSchema, filesRequest, offerKey, type CreateValues } from "./createForm";
import ExtraFields from "./ExtraFields";
import GpuFields from "./GpuFields";
import ImageFields from "./ImageFields";
import LaunchFields from "./LaunchFields";
import MachineFields from "./MachineFields";
import PrivilegedField from "./PrivilegedField";
import { SSHKeySelect } from "./SSHKeySelect";
import { useCreateOptions, type CreateOptions } from "./useCreateOptions";
import VolumeFields from "./VolumeFields";

/** Chosen is what the form says so far that the machines depend on. */
export type Chosen = Pick<ComputeContainerCreateRequest, "image" | "volume" | "mounts"> & { privileged: boolean };

export interface ComputeContainerFormProps {
  title: string;
  submitLabel: string;
  /** The image it starts with. */
  image?: string;
  /**
   * The fields for the machines of several containers that are made alike, in
   * place of one container's GPUs: the request names no GPU and no size, and its
   * volume is one for all or one on each machine.
   */
  machines?: (chosen: Chosen) => ReactNode;
  /** Sends the request; what it throws is shown in the form, which stays open. */
  submit: (request: ComputeContainerCreateRequest) => Promise<void>;
  /** Ways on from what submit threw; again sends the form once more. */
  waysOn?: (cause: unknown, again: () => void, submitting: boolean) => ReactNode;
  onClose: () => void;
}

/** The dialog that describes a new container, or several alike. */
export default function ComputeContainerForm({ title, submitLabel, image, machines, submit, waysOn, onClose }: ComputeContainerFormProps) {
  const { t } = useTranslation("computeContainers");
  const { t: tCommon } = useTranslation("common");
  const { options, error: loadError, retry, keyAdded } = useCreateOptions();
  const formRef = useRef<HTMLFormElement>(null);
  const form = useForm<CreateValues>({ resolver: zodResolver(createSchema(t, !!options?.sshKeys.length)), shouldFocusError: false, defaultValues: createDefaults(image) });
  const [submitting, setSubmitting] = useState(false);
  const [failure, setFailure] = useState<{ cause: unknown } | null>(null);
  const several = !!machines;

  // Chosen at first: the storage the server marks as the default, and the GPU model and the SSH key where there is only one.
  useEffect(() => {
    if (!options) return;
    if (several) {
      form.setValue("count", 0);
      form.setValue("volumeMode", options.storages.some((item) => item.shared) ? "new" : "own");
    }
    const storages = several ? options.storages.filter((item) => item.shared === (form.getValues("volumeMode") === "new")) : options.storages;
    const storage = storages.find((item) => item.is_default) ?? (several && storages.length === 1 ? storages[0] : undefined);
    if (storage && !form.getValues("storageId")) form.setValue("storageId", String(storage.id));
    const offers = options.offers.items;
    if (offers.length === 0) form.setValue("count", 0);
    if (options.sshKeys.length === 1) form.setValue("sshKeyIds", [String(options.sshKeys[0].id)]);
    if (!several && offers.length === 1 && !form.getValues("model")) form.setValue("model", offerKey(offers[0]));
  }, [options, form, several]);

  const send = async (values: CreateValues) => {
    setSubmitting(true);
    setFailure(null);
    try {
      await submit(createRequest(values, options!.offers));
    } catch (cause) {
      setFailure({ cause });
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog open onOpenChange={(next) => { if (!next && !submitting) onClose(); }} disablePointerDismissal>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={submitting} className="flex flex-col" style={{ width: "min(680px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }}>
        <DialogHeader><DialogTitle>{title}</DialogTitle></DialogHeader>
        <form ref={formRef} noValidate className="flex min-h-0 flex-col gap-4" onSubmit={formSubmit(form, () => formRef.current, send)}>
          <div className="relative flex min-h-0 flex-col gap-4 overflow-auto p-1">
            {loadError && !options
              ? <Notice tone="danger" role="alert" title={t("create.loadFailed")} action={<Button type="button" variant="secondary" size="sm" onClick={retry}>{t("create.retry")}</Button>}>{loadError.message}</Notice>
              : !options
                ? <Spinner label={t("create.loading")} />
                : <Fields form={form} options={options} machines={machines} onKeyAdded={keyAdded} />}
          </div>
          {failure && (
            <Notice tone="danger" role="alert" title={apiErrorText(tCommon, failure.cause)}>
              {waysOn?.(failure.cause, () => void send(form.getValues()), submitting)}
            </Notice>
          )}
          <DialogFooter>
            <Button type="button" variant="ghost" disabled={submitting} onClick={onClose}>{t("create.cancel")}</Button>
            <Button type="submit" variant="primary" loading={submitting} disabled={!options}>{submitLabel}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function Fields({ form, options, machines, onKeyAdded }: {
  form: ReturnType<typeof useForm<CreateValues>>;
  options: CreateOptions;
  machines: ComputeContainerFormProps["machines"];
  onKeyAdded: (key: SSHKey) => void;
}) {
  const { t } = useTranslation("computeContainers");
  const { privileged: offered } = options.offers;
  const values = useWatch({ control: form.control, compute: ({ image, privileged, volumeMode, volumeName, storageId, limitGiB, hardLimit, volumeId, mounts }: CreateValues) =>
    ({ image, privileged, volumeMode, volumeName, storageId, limitGiB, hardLimit, volumeId, mounts }) });
  const { image, privileged } = values;
  const hardware = machines
    ? machines({ image: image.trim(), privileged, ...filesRequest(values) })
    : offered && privileged ? <MachineFields form={form} items={offered.items} usable={offered.usable_nodes} /> : <GpuFields form={form} site={options.offers} />;
  return (
    <>
      <FormField control={form.control} name="name" label={t("create.name")} description={t("create.nameRule")} required>
        {(binding) => <Input {...binding} autoFocus />}
      </FormField>
      {machines && hardware}
      <ImageFields form={form} official={options.offers.images} catalog={options.images} publicPorts={options.offers.public_ports} />
      {offered && <PrivilegedField form={form} offers={offered} />}
      {!machines && hardware}
      <VolumeFields form={form} site={options.offers} storages={options.storages} volumes={options.volumes} several={!!machines} />
      <FormField control={form.control} name="sshKeyIds" label={t("keys.own")} description={t(options.sshKeys.length ? "create.keysHelp" : "create.keysEmpty")} required={options.sshKeys.length > 0}>
        {(binding) => <SSHKeySelect {...binding} keys={options.sshKeys} onAdded={onKeyAdded} />}
      </FormField>
      <LaunchFields form={form} />
      <ExtraFields form={form} models={options.models} sharedDirs={options.sharedDirs} publicPorts={options.offers.public_ports} />
    </>
  );
}
