import { useCallback, useEffect, useRef, useState } from "react";
import { useForm, useWatch } from "react-hook-form";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import {
  api,
  type AIConfig,
  type AIConfigTestResult,
  type AIPreset,
  type AIPresetDictionary,
  type AIProxyMode,
} from "../../api";
import { OutboundHostAccess, useOutboundHostAccess } from "../../components/OutboundHostAccess";
import type { AlertStatus } from "../../components/ui/alert";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { Switch } from "../../ui-kit/Switch";
import { message } from "../../ui-kit/feedback";
import { FormField } from "../../ui-kit/form/FormField";
import { formSubmit } from "../../ui-kit/form/submit";
import { Notice } from "../../ui-kit/Notice";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { PasswordInput } from "../../ui-kit/PasswordInput";
import { Spinner } from "../../ui-kit/Spinner";

/**
 * presetLabel words a preset's stable name; a name this console has no label
 * for - a preset a newer server added - is shown as the server spells it.
 */
export const presetLabel = (t: TFunction, preset: string) =>
  preset ? t(`ai.presetName.${preset}`, { defaultValue: preset }) : preset;

/**
 * usePresetDictionary loads the server's preset table while the dialog is
 * open: the addresses, starting models and image switches a preset fills in
 * are the server's, the same table a create fills from.
 */
function usePresetDictionary(open: boolean) {
  const [dictionary, setDictionary] = useState<AIPresetDictionary | null>(null);
  const [error, setError] = useState<string | null>(null);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  const load = useCallback(() => {
    setError(null);
    api
      .aiPresets()
      .then((dict) => { if (mounted.current) setDictionary(dict); })
      .catch((e) => { if (mounted.current) setError((e as Error).message); });
  }, []);
  useEffect(() => {
    if (open && !dictionary) load();
  }, [open, dictionary, load]);
  return { dictionary, error, retry: load };
}

/** IMAGE_RESULTS word each answer of the image check. */
const IMAGE_RESULTS: Record<NonNullable<AIConfigTestResult["image"]>, { tone: AlertStatus; text: string }> = {
  accepted: { tone: "success", text: "ai.imageAccepted" },
  ignored: { tone: "warning", text: "ai.imageIgnored" },
  rejected: { tone: "warning", text: "ai.imageRejected" },
  unknown: { tone: "info", text: "ai.imageUnknown" },
};

/**
 * TEST_RESULTS word each answer the server's connection test distinguishes.
 * The distinctions are the ones an operator acts on differently: a wrong
 * address, a wrong key, a model the endpoint does not serve, a host the
 * platform refuses to call, and a service that does not answer at all.
 */
const TEST_RESULTS: Record<AIConfigTestResult["outcome"], { tone: AlertStatus; text: string }> = {
  ok: { tone: "success", text: "ai.testOk" },
  connection: { tone: "danger", text: "ai.testConnection" },
  blocked: { tone: "danger", text: "ai.testBlocked" },
  auth: { tone: "danger", text: "ai.testAuth" },
  path: { tone: "danger", text: "ai.testPath" },
  model: { tone: "danger", text: "ai.testModel" },
  http: { tone: "warning", text: "ai.testHttp" },
};

interface FormValues {
  preset: AIPreset;
  name: string;
  base_url: string;
  model: string;
  api_key: string;
  is_default: boolean;
  proxy_mode: AIProxyMode;
  proxy_url: string;
  image_input: boolean;
}

const EMPTY_VALUES: FormValues = {
  preset: "",
  name: "",
  base_url: "",
  model: "",
  api_key: "",
  is_default: true,
  proxy_mode: "management",
  proxy_url: "",
  image_input: false,
};

function initialFormValues(editing: AIConfig | undefined, dictionary: AIPresetDictionary): FormValues {
  if (editing) {
    return {
      preset: editing.preset,
      name: editing.name,
      base_url: editing.base_url,
      model: editing.model,
      api_key: "",
      is_default: editing.is_default,
      proxy_mode: editing.proxy_mode || "management",
      proxy_url: "",
      image_input: editing.image_input,
    };
  }
  const first = dictionary.presets[0];
  return {
    preset: first?.name ?? "",
    name: "",
    base_url: first?.base_url ?? "",
    model: first?.model ?? "",
    api_key: "",
    is_default: true,
    proxy_mode: "management",
    proxy_url: "",
    image_input: first?.image_input ?? false,
  };
}

/**
 * AIConfigModal adds an AI service, or edits one in place. An edit is
 * prefilled from the stored service and leaves the key blank, because the API
 * never sends a key back: a blank field keeps the stored one, and typing a new
 * key replaces it. A custom proxy is the same: the stored one is only ever
 * shown masked, so a blank field keeps it.
 */
export default function AIConfigModal({
  open,
  editing,
  onClose,
  onDone,
}: {
  open: boolean;
  editing?: AIConfig;
  onClose: () => void;
  onDone: () => void;
}) {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const formRef = useRef<HTMLFormElement>(null);
  const form = useForm<FormValues>({ mode: "onChange", shouldFocusError: false, defaultValues: EMPTY_VALUES });
  const baseURL = useWatch({ control: form.control, name: "base_url" });
  const proxyMode = useWatch({ control: form.control, name: "proxy_mode" });
  const outboundAccess = useOutboundHostAccess([baseURL ?? ""], open);
  const { dictionary, error: dictionaryError, retry } = usePresetDictionary(open);
  const [submitting, setSubmitting] = useState(false);
  const [testing, setTesting] = useState<"text" | "image" | null>(null);
  const [testResult, setTestResult] = useState<AIConfigTestResult | null>(null);
  const submittingRef = useRef(false);
  const testingRef = useRef(false);

  // Initialize once per opening or target change so background refreshes that
  // hand in a new editing object reference never wipe unsaved edits; closing
  // forgets the session so reopening starts clean without a stale test result.
  const startedFor = useRef<string | null>(null);
  useEffect(() => {
    if (!open) {
      startedFor.current = null;
      setTestResult(null);
      return;
    }
    if (!dictionary) return;
    const target = editing ? `edit-${editing.id}` : "add";
    if (startedFor.current === target) return;
    startedFor.current = target;
    setTestResult(null);
    form.reset(initialFormValues(editing, dictionary));
  }, [open, dictionary, editing, form]);

  const presets = dictionary?.presets ?? [];
  const first = presets[0];
  // The stored custom proxy, kept while the field is left blank.
  const storedProxy = editing?.proxy_mode === "custom" ? editing.proxy_url : undefined;

  const onPreset = (value: AIPreset) => {
    const p = presets.find((x) => x.name === value);
    if (p) {
      form.setValue("base_url", p.base_url, { shouldValidate: !!form.getFieldState("base_url").error });
      form.setValue("model", p.model, { shouldValidate: !!form.getFieldState("model").error });
      form.setValue("image_input", p.image_input);
    }
  };

  // proxyFields is the proxy choice as a request carries it: the URL only for
  // custom and only when typed, so a blank field keeps the stored proxy.
  const proxyFields = (values: FormValues) => ({
    proxy_mode: values.proxy_mode,
    ...(values.proxy_mode === "custom" && values.proxy_url ? { proxy_url: values.proxy_url } : {}),
  });

  // test asks the endpoint about the values in the form, before they are
  // saved: only the address and the model are required, so an operator can try
  // an address without having filled in a name yet. The other values are read
  // unvalidated - a key typed here is what the test must use. checkImage also
  // sends a small image and sets the image switch from the answer.
  const test = async (checkImage: boolean) => {
    if (testingRef.current) return;
    const fields: (keyof FormValues)[] = ["base_url", "model"];
    if (form.getValues("proxy_mode") === "custom") fields.push("proxy_url");
    const valid = await form.trigger(fields, { shouldFocus: true });
    if (!valid) return;
    const values = form.getValues();
    testingRef.current = true;
    setTesting(checkImage ? "image" : "text");
    setTestResult(null);
    try {
      await outboundAccess.authorize();
      const result = await api.testAIConfig({
        id: editing?.id,
        base_url: values.base_url,
        // An empty key on an edit means "keep the stored one"; the server
        // uses it only for the service's own address.
        api_key: values.api_key || undefined,
        model: values.model,
        ...proxyFields(values),
        ...(checkImage ? { check_image: true } : {}),
      });
      setTestResult(result);
      // Only a definite answer moves the switch; an unknown one leaves the
      // operator's choice alone.
      if (result.image === "accepted") form.setValue("image_input", true);
      // An endpoint that answered without seeing the image is as good as
      // one that refused it: a pasted screenshot would be dropped silently.
      if (result.image === "rejected" || result.image === "ignored") form.setValue("image_input", false);
    } catch (e) {
      // The test request itself failed (an invalid address, an expired
      // session) rather than the endpoint answering badly.
      message.error(t("error.save", { detail: (e as Error).message }));
    } finally {
      testingRef.current = false;
      setTesting(null);
    }
  };

  // A rejected validation leaves the dialog open on the fields it marked;
  // it is not a failed save, so it shows no message.
  const handleValidSubmit = formSubmit(form, () => formRef.current, async (v) => {
    if (!dictionary || submittingRef.current) return;
    submittingRef.current = true;
    setSubmitting(true);
    try {
      await outboundAccess.authorize();
      if (editing) {
        await api.updateAIConfig(editing.id, {
          name: v.name,
          preset: v.preset,
          base_url: v.base_url,
          model: v.model,
          is_default: !!v.is_default,
          image_input: !!v.image_input,
          ...proxyFields(v),
          // Left out unless typed, so the stored key survives the edit.
          ...(v.api_key ? { api_key: v.api_key } : {}),
        });
        message.success(t("ai.updated"));
      } else {
        await api.createAIConfig({
          name: v.name,
          preset: v.preset,
          base_url: v.base_url,
          api_key: v.api_key ?? "",
          model: v.model,
          is_default: !!v.is_default,
          image_input: !!v.image_input,
          ...proxyFields(v),
        });
        message.success(t("ai.added"));
      }
      form.reset(initialFormValues(editing, dictionary));
      setTestResult(null);
      onDone();
    } catch (e) {
      message.error(t(editing ? "error.update" : "error.add", { detail: (e as Error).message }));
    } finally {
      submittingRef.current = false;
      setSubmitting(false);
    }
  });

  const close = () => {
    if (!submittingRef.current) onClose();
  };

  const result = testResult ? TEST_RESULTS[testResult.outcome] ?? TEST_RESULTS.http : null;
  const imageResult = testResult?.image ? IMAGE_RESULTS[testResult.image] : null;

  return (
    <Dialog
      open={open}
      onOpenChange={(next, details) => {
        if (next) return;
        if (submittingRef.current) { details.cancel(); return; }
        onClose();
      }}
      disablePointerDismissal={submitting}
    >
      <DialogContent className="flex flex-col" size="lg" closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={submitting}>
        <DialogHeader>
          <DialogTitle>{editing ? t("ai.editService") : t("ai.addService")}</DialogTitle>
        </DialogHeader>
        <form
          ref={formRef}
          noValidate
          className="flex min-h-0 flex-col"
          onSubmit={(event) => {
            if (!dictionary || submittingRef.current) { event.preventDefault(); return; }
            void handleValidSubmit(event);
          }}
          onKeyDown={(event) => {
            if (event.key === "Enter" && (event.target instanceof HTMLInputElement || event.nativeEvent.isComposing || event.keyCode === 229)) event.preventDefault();
          }}
        >
          <div className="relative -mx-1 flex min-h-0 flex-col gap-4 overflow-y-auto px-1 pb-1">
            {!dictionary && dictionaryError && (
              <Notice
                tone="danger"
                title={t("ai.presetsFailed", { detail: dictionaryError })}
                action={<Button type="button" variant="secondary" size="sm" onClick={retry}>{t("ai.retry")}</Button>}
              />
            )}
            {!dictionary && !dictionaryError && <Spinner label={t("ai.presetsLoading")} />}
            {dictionary && (
              <>
                <FormField control={form.control} name="preset" label={t("ai.preset")} required rules={{ required: t("deployments:yieldPolicy.error.required", { field: t("ai.preset") }) }}>
                  {(field) => (
                    <OptionSelect
                      {...field}
                      aria-label={t("ai.preset")}
                      options={presets.map((preset) => ({ value: preset.name, label: presetLabel(t, preset.name) }))}
                      onChange={(value) => { field.onChange(value); onPreset(value); }}
                    />
                  )}
                </FormField>
                <FormField
                  control={form.control}
                  name="name"
                  label={t("ai.name")}
                  required
                  rules={{ validate: (value) => Boolean(value?.trim()) || t("ai.nameRequired") }}
                >
                  {(field) => <Input {...field} value={field.value ?? ""} aria-label={t("ai.name")} placeholder={t("ai.namePlaceholder")} />}
                </FormField>
                <FormField
                  control={form.control}
                  name="base_url"
                  label={t("ai.baseUrl")}
                  description={t("ai.baseUrlHint")}
                  required
                  rules={{ validate: (value) => Boolean(value?.trim()) || t("ai.baseUrlRequired") }}
                >
                  {(field) => <Input {...field} value={field.value ?? ""} aria-label={t("ai.baseUrl")} placeholder="https://api.deepseek.com" />}
                </FormField>
                <OutboundHostAccess access={outboundAccess} />
                <FormField
                  control={form.control}
                  name="model"
                  label={t("ai.model")}
                  required
                  rules={{ validate: (value) => Boolean(value?.trim()) || t("ai.modelRequired") }}
                >
                  {(field) => <Input {...field} value={field.value ?? ""} aria-label={t("ai.model")} placeholder={first?.model || undefined} />}
                </FormField>
                <FormField
                  control={form.control}
                  name="api_key"
                  label={t("ai.upstreamKey")}
                  required={!editing}
                  rules={editing ? undefined : { validate: (value) => Boolean(value?.trim()) || t("ai.keyRequired") }}
                >
                  {({ value: _key, ...field }) => (
                    <PasswordInput
                      key={open ? editing?.id : "closed"}
                      {...field}
                      aria-label={t("ai.upstreamKey")}
                      placeholder={editing ? t("ai.keyKeep") : "sk-…"}
                      autoComplete="new-password"
                    />
                  )}
                </FormField>
                <FormField
                  control={form.control}
                  name="proxy_mode"
                  label={t("ai.proxy")}
                  description={proxyMode ? t(`ai.proxyModeHint.${proxyMode}`) : undefined}
                >
                  {(field) => (
                    <OptionSelect
                      {...field}
                      aria-label={t("ai.proxy")}
                      options={dictionary.proxy_modes.map((mode) => ({ value: mode, label: t(`ai.proxyMode.${mode}`) }))}
                    />
                  )}
                </FormField>
                {proxyMode === "custom" && (
                  <FormField
                    control={form.control}
                    name="proxy_url"
                    label={t("ai.proxyUrl")}
                    description={storedProxy ? t("ai.proxyUrlStored", { url: storedProxy }) : t("ai.proxyUrlHint")}
                    required={!storedProxy}
                    rules={{
                      validate: (value, values) =>
                        values.proxy_mode !== "custom" || Boolean(storedProxy) || Boolean(value?.trim()) || t("ai.proxyUrlRequired"),
                    }}
                  >
                    {(field) => (
                      <Input
                        {...field}
                        value={field.value ?? ""}
                        aria-label={t("ai.proxyUrl")}
                        placeholder={storedProxy ? t("ai.keyKeep") : "http://user:password@proxy.example.com:3128"}
                        autoComplete="off"
                      />
                    )}
                  </FormField>
                )}
                <FormField control={form.control} name="image_input" label={t("ai.imageInput")} description={t("ai.imageInputHint")}>
                  {(field) => (
                    <div className="flex items-center gap-2">
                      <Switch
                        id={field.id}
                        name={field.name}
                        inputRef={field.ref}
                        label={t("ai.imageInput")}
                        labelVisibility="sr-only"
                        className="p-0"
                        checked={field.value}
                        onCheckedChange={field.onChange}
                      />
                      <Button type="button" variant="secondary" size="sm" onClick={() => void test(true)} loading={testing === "image"} disabled={testing === "text"}>
                        {t("ai.imageCheck")}
                      </Button>
                    </div>
                  )}
                </FormField>
                <FormField
                  control={form.control}
                  name="is_default"
                  label={t("ai.setDefault")}
                  // While any service is stored exactly one of them is the one the
                  // assistant uses, and the server refuses to clear the mark on that one
                  // rather than leaving every stored service unused. The switch cannot
                  // therefore offer to clear it: turning it off here would only produce a
                  // rejection the operator cannot act on from this dialog.
                  description={editing?.is_default ? t("ai.defaultLocked") : undefined}
                >
                  {(field) => (
                    <Switch
                      id={field.id}
                      name={field.name}
                      inputRef={field.ref}
                      label={t("ai.setDefault")}
                      labelVisibility="sr-only"
                      className="p-0"
                      checked={field.value}
                      onCheckedChange={field.onChange}
                      disabled={editing?.is_default}
                    />
                  )}
                </FormField>
                <div className="flex flex-col gap-2">
                  <div>
                    <Button type="button" variant="secondary" onClick={() => void test(false)} loading={testing === "text"} disabled={testing === "image"}>
                      {t("ai.test")}
                    </Button>
                  </div>
                  {testResult && result && (
                    <Notice tone={result.tone} title={t(result.text)}>
                      <span className="text-fg-muted">
                        {[testResult.detail, t("ai.testAddress", { url: testResult.base_url }), t("ai.testLatency", { ms: testResult.latency_ms })]
                          .filter(Boolean)
                          .join(" · ")}
                      </span>
                    </Notice>
                  )}
                  {imageResult && (
                    <Notice tone={imageResult.tone} title={t(imageResult.text)}>
                      {testResult?.image_detail ? <span className="text-fg-muted">{testResult.image_detail}</span> : undefined}
                    </Notice>
                  )}
                </div>
              </>
            )}
          </div>
          <DialogFooter>
            <Button type="button" variant="ghost" disabled={submitting} onClick={close}>{t("common.cancel")}</Button>
            <Button type="submit" variant="primary" loading={submitting} disabled={!dictionary}>{editing ? t("common.save") : t("common.add")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
