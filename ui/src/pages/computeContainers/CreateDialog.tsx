import { useEffect, useRef, useState } from "react";
import { useForm, useWatch } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { useTranslation } from "react-i18next";
import { APIError, apiErrorText } from "../../apiError";
import { computeContainerApi, type ComputeContainer, type ComputeContainerCreateRequest, type SSHKey, type StartOption } from "../../computeContainerApi";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { message } from "../../ui-kit/feedback";
import { FormField } from "../../ui-kit/form/FormField";
import { formSubmit } from "../../ui-kit/form/submit";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { createDefaults, createRequest, createSchema, offerKey, type CreateValues } from "./createForm";
import ExtraFields from "./ExtraFields";
import GpuFields from "./GpuFields";
import ImageFields from "./ImageFields";
import LaunchFields from "./LaunchFields";
import MachineFields from "./MachineFields";
import PrivilegedField from "./PrivilegedField";
import { SSHKeySelect } from "./SSHKeySelect";
import StartOptionButtons from "./StartOptionButtons";
import { applyStartOption, startOptionsOf } from "./startOptions";
import { useCreateOptions, type CreateOptions } from "./useCreateOptions";
import VolumeFields from "./VolumeFields";

type Props = { image: string; onClose: () => void; onCreated: (container: ComputeContainer) => void };

export default function CreateDialog({ open, ...props }: Props & { open: boolean }) {
  return open ? <CreateForm {...props} /> : null;
}

function CreateForm({ image, onClose, onCreated }: Props) {
  const { t } = useTranslation("computeContainers");
  const { t: tCommon } = useTranslation("common");
  const { options, error: loadError, retry, keyAdded } = useCreateOptions();
  const formRef = useRef<HTMLFormElement>(null);
  const form = useForm<CreateValues>({ resolver: zodResolver(createSchema(t, !!options?.sshKeys.length)), shouldFocusError: false, defaultValues: createDefaults(image) });
  const [submitting, setSubmitting] = useState(false);
  const [failure, setFailure] = useState<{ text: string; options: StartOption[] } | null>(null);

  // Chosen at first: the storage the server marks as the default, and the GPU model and the SSH key where there is only one.
  useEffect(() => {
    if (!options) return;
    const storage = options.storages.find((item) => item.is_default);
    if (storage && !form.getValues("storageId")) form.setValue("storageId", String(storage.id));
    const offers = options.offers.items;
    if (offers.length === 0) form.setValue("count", 0);
    if (options.sshKeys.length === 1) form.setValue("sshKeyIds", [String(options.sshKeys[0].id)]);
    if (offers.length === 1 && !form.getValues("model")) form.setValue("model", offerKey(offers[0]));
  }, [options, form]);

  const send = async (request: ComputeContainerCreateRequest) => {
    setSubmitting(true);
    setFailure(null);
    try {
      const container = await computeContainerApi.create(request);
      message.success(t("create.created", { name: container.name }));
      onCreated(container);
    } catch (cause) {
      setFailure({ text: apiErrorText(tCommon, cause), options: cause instanceof APIError ? startOptionsOf(cause) : [] });
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog open onOpenChange={(next) => { if (!next && !submitting) onClose(); }} disablePointerDismissal>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={submitting} className="flex flex-col" style={{ width: "min(680px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }}>
        <DialogHeader><DialogTitle>{t("create.title")}</DialogTitle></DialogHeader>
        <form ref={formRef} noValidate className="flex min-h-0 flex-col gap-4"
          onSubmit={formSubmit(form, () => formRef.current, (values) => send(createRequest(values, options!.offers)))}>
          <div className="relative flex min-h-0 flex-col gap-4 overflow-auto p-1">
            {loadError && !options
              ? <Notice tone="danger" role="alert" title={t("create.loadFailed")} action={<Button type="button" variant="secondary" size="sm" onClick={retry}>{t("create.retry")}</Button>}>{loadError.message}</Notice>
              : !options
                ? <Spinner label={t("create.loading")} />
                : <Fields form={form} options={options} onKeyAdded={keyAdded} />}
          </div>
          {failure && (
            <Notice tone="danger" role="alert" title={failure.text}>
              {failure.options.length > 0 && <StartOptionButtons options={failure.options} disabled={submitting}
                onChoose={(option) => void send(applyStartOption(createRequest(form.getValues(), options!.offers), option))} />}
            </Notice>
          )}
          <DialogFooter>
            <Button type="button" variant="ghost" disabled={submitting} onClick={onClose}>{t("create.cancel")}</Button>
            <Button type="submit" variant="primary" loading={submitting} disabled={!options}>{t("create.submit")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function Fields({ form, options, onKeyAdded }: { form: ReturnType<typeof useForm<CreateValues>>; options: CreateOptions; onKeyAdded: (key: SSHKey) => void }) {
  const { t } = useTranslation("computeContainers");
  const { privileged } = options.offers;
  const machine = useWatch({ control: form.control, name: "privileged" });
  return (
    <>
      <FormField control={form.control} name="name" label={t("create.name")} description={t("create.nameRule")} required>
        {(binding) => <Input {...binding} autoFocus />}
      </FormField>
      <ImageFields form={form} official={options.offers.images} catalog={options.images} publicPorts={options.offers.public_ports} />
      {privileged && <PrivilegedField form={form} offers={privileged} />}
      {privileged && machine ? <MachineFields form={form} items={privileged.items} usable={privileged.usable_nodes} /> : <GpuFields form={form} site={options.offers} />}
      <VolumeFields form={form} site={options.offers} storages={options.storages} volumes={options.volumes} />
      <FormField control={form.control} name="sshKeyIds" label={t("keys.own")} description={t(options.sshKeys.length ? "create.keysHelp" : "create.keysEmpty")} required={options.sshKeys.length > 0}>
        {(binding) => <SSHKeySelect {...binding} keys={options.sshKeys} onAdded={onKeyAdded} />}
      </FormField>
      <LaunchFields form={form} />
      <ExtraFields form={form} models={options.models} sharedDirs={options.sharedDirs} publicPorts={options.offers.public_ports} />
    </>
  );
}
