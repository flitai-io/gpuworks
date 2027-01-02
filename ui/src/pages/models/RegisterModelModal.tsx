import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import { useForm, useWatch } from "react-hook-form";
import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from "../../components/ui/accordion";
import { Input } from "../../components/ui/input";
import { Checkbox } from "../../components/ui/checkbox";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import {
  api,
  type LocalModelPreview,
  type RegisteredModel,
  type URLModelPreview,
} from "../../api";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { Facts, type Fact } from "../../ui-kit/Facts";
import { FormField } from "../../ui-kit/form/FormField";
import { message } from "../../ui-kit/feedback";
import { Select, SelectContent, SelectItem, SelectTrigger } from "../../ui-kit/Select";
import { APIError, apiErrorText, productMessageText } from "../../apiError";
import { fetchHuggingFaceMetadata } from "../../modelmeta";
import { Modalities, ReadmeBox } from "../ModelsPageParts";
import { formatBytes } from "../../format";
import { PlaceSelect } from "./PlaceSelect";
import { Labeled, TaskDialog } from "./TaskDialog";
import { useLocalStorageChoice } from "./useStorages";
import NodePicker from "../../nodes/NodePicker";
import { directoryRejected, forceableRefusal, localRegistrationErrorText, modelDirFindingsText } from "./localRegistrationError";
import { HelpTip } from "../../ui-kit/HelpTip";
import { manifestGrants, useConsoleActions } from "../../extensions/featureAccess";
import { OutboundHostAccess, useOutboundHostAccess } from "../../components/OutboundHostAccess";

// The two-step sources are the ones whose identity cannot be typed from
// memory: a node path and an HTTP directory are both read first and confirmed
// second, so the operator sees what will be registered before anything is
// written.
const previewSources = new Set(["local", "url"]);
// The refusals POST /models lifts with force: true.
const sourceLacksIt = new Set(["MODEL_REPO_NOT_FOUND", "MODEL_REVISION_NOT_FOUND"]);

type RegisterModalProps = {
  open: boolean;
  onClose: () => void;
  onDone: () => void;
  localDirectory?: { node: string; path: string; storageId: number };
  manualSeed?: { source: string; id: string; offline: boolean; revision?: string };
};

/** Enter in a field that has its own step; the Enter that ends an input method's word is not one. */
const onEnter = (step: () => void) => (event: KeyboardEvent<HTMLInputElement>) => {
  if (event.key !== "Enter" || event.nativeEvent.isComposing || event.keyCode === 229) return;
  event.preventDefault();
  step();
};

type Values = { source?: string; source_id?: string; name?: string; revision?: string; source_url?: string; node_uuid?: string; path?: string };

export function RegisterModal({ open, onClose, onDone, manualSeed, localDirectory }: RegisterModalProps) {
  const { t, i18n } = useTranslation("models");
  const { t: providers } = useTranslation("providers");
  const initial = (): Values => ({
    revision: manualSeed?.revision || "",
    name: manualSeed?.revision !== undefined ? manualSeed.id : undefined,
    source: localDirectory ? "local" : manualSeed?.source || undefined,
    source_id: manualSeed?.id,
    node_uuid: localDirectory?.node,
    path: localDirectory?.path,
    source_url: undefined,
  });
  const form = useForm<Values>({ defaultValues: initial(), mode: "onChange", shouldFocusError: false });
  const { control } = form;
  const [submitting, setSubmitting] = useState(false);
  const running = useRef(false);
  const { actions, manifest } = useConsoleActions();
  const canReadNodes = manifestGrants(manifest, "nodes.read");
  const canReadSources = manifestGrants(manifest, "pull.read");
  const fromCatalog = manualSeed?.revision !== undefined;
  const [registrationError, setRegistrationError] = useState("");
  // The site said it has no such repository or revision: the server registers it only when asked to.
  const [refusal, setRefusal] = useState<APIError | null>(null);
  // The identity is already registered: the server names that model, and
  // the dialog offers to open it instead (GWKS-559).
  const [taken, setTaken] = useState<APIError | null>(null);
  const [previewing, setPreviewing] = useState(false);
  const [force, setForce] = useState(false);
  // Why the node directory was refused; forcing is offered only when the
  // server says it would register the directory.
  const [problem, setProblem] = useState<{ text: string; rejected: boolean; forceable: boolean } | null>(null);
  const refuse = (e: unknown) => {
    const forceable = forceableRefusal(e);
    setProblem({ text: localRegistrationErrorText(t, e), rejected: directoryRejected(e), forceable });
    if (!forceable) setForce(false);
  };
  const previewRequest = useRef(0);
  const [preview, setPreview] = useState<LocalModelPreview | null>(null);
  const [urlPreview, setURLPreview] = useState<URLModelPreview | null>(null);
  const source = useWatch({ control, name: "source" });
  const directoryURL = useWatch({ control, name: "source_url" });
  const canConfigure = actions.has("server.configure");
  const outbound = useOutboundHostAccess([directoryURL ?? ""], open && source === "url" && canConfigure);
  // Which local storage a registered path belongs to is only asked when there
  // is more than one; otherwise the request carries no storage_id, as before.
  const localStorages = useLocalStorageChoice(open && source === "local" && !localDirectory);
  const [storageId, setStorageId] = useState<number>();
  const effectiveStorageId = localDirectory?.storageId ?? (localStorages.choose ? storageId ?? localStorages.defaultId : undefined);
  const parsed = source === "url" ? urlPreview : preview;
  // The server names one catalog repository the directory may be; it is offered, never filled in,
  // and the offer stands until the model ID is changed.
  const [idHintOpen, setIDHintOpen] = useState(false);
  const idHint = source === "local" && idHintOpen ? preview?.source_id_hint : undefined;
  const suggestedID = typeof idHint?.params?.repo === "string" ? idHint.params.repo : "";
  // What the last reading of the directory was for has changed: its answer is no longer wanted.
  const dropPreview = () => { previewRequest.current++; setPreviewing(false); setPreview(null); setURLPreview(null); };
  const reset = () => { dropPreview(); setForce(false); setProblem(null); form.reset(initial()); setRefusal(null); setTaken(null); setRegistrationError(""); setStorageId(undefined); };
  // Opened again it starts from what it was opened with; closing or unmounting drops any in-flight preview.
  useEffect(() => {
    if (open) reset();
    else dropPreview();
    return () => { previewRequest.current++; };
  }, [open]);
  /** Fills fields in; a mark left on them by an earlier check goes. */
  const fill = (values: Values) => {
    const names = Object.keys(values) as (keyof Values)[];
    names.forEach((name) => form.setValue(name, values[name]));
    form.clearErrors(names);
  };
  /** What a change by the user takes with it. */
  const changed = (name: keyof Values) => {
    setRefusal(null);
    setTaken(null);
    if (name === "node_uuid" || name === "path") { dropPreview(); setForce(false); setProblem(null); }
    if (name === "source_id") setIDHintOpen(false);
    if (name === "source_url") dropPreview();
    if (name === "source") {
      dropPreview(); setForce(false); setProblem(null);
      fill({ source_id: "", name: "", revision: "", source_url: "", node_uuid: undefined, path: "" });
    }
  };
  const previewLocal = async () => {
    if (!await form.trigger(["node_uuid", "path"], { shouldFocus: true })) return;
    const values = form.getValues();
    const request = ++previewRequest.current;
    setPreviewing(true);
    try {
      const result = await api.previewLocalModel(values.node_uuid!, values.path!, localDirectory?.storageId);
      if (request !== previewRequest.current) return;
      setProblem(null);
      setPreview(result);
      setIDHintOpen(true);
      fill({ source_id: result.source_id, name: result.name });
    } catch (e) {
      if (request !== previewRequest.current) return;
      refuse(e);
    } finally {
      if (request === previewRequest.current) setPreviewing(false);
    }
  };
  const previewURL = async () => {
    // A missing directory URL is already reported by the field itself; the
    // parse simply does not start, rather than raising past the button.
    if (previewing || submitting || !await form.trigger("source_url", { shouldFocus: true })) return;
    const url = form.getValues("source_url")!;
    const request = ++previewRequest.current;
    setPreviewing(true);
    try {
      await outbound.authorize();
      if (request !== previewRequest.current) return;
      const result = await api.previewURLModel(url);
      if (request !== previewRequest.current) return;
      setURLPreview(result);
      fill({ source_url: result.source_url, source_id: result.source_id, name: result.name });
    } catch (e) {
      if (request !== previewRequest.current) return;
      message.error(t("register.previewFailed", { detail: (e as Error).message }));
    } finally {
      if (request === previewRequest.current) setPreviewing(false);
    }
  };
  const submit = async (forceRepository = false) => {
    // A rejected validation leaves the dialog open on the fields it marked; it is not a failed
    // registration, so it returns without a message and without a request.
    if (running.current || previewing) return;
    if (!await form.trigger(undefined, { shouldFocus: true }) || running.current) return;
    const v = form.getValues();
    if (v.source === "local" && !preview && !force) { await previewLocal(); return; }
    if (v.source === "url" && !urlPreview) { await previewURL(); return; }
    setRegistrationError("");
    setRefusal(null);
    setTaken(null);
    running.current = true;
    setSubmitting(true);
    try {
      let registered: RegisteredModel | undefined;
      if (v.source === "local") registered = await api.registerLocalModel({ ...(force ? { force: true } : {}), ...(localDirectory ? { create_only: true } : {}), node_uuid: v.node_uuid!, path: v.path!, source_id: preview ? v.source_id : undefined, name: v.name, ...(effectiveStorageId ? { storage_id: effectiveStorageId } : {}) });
      else if (v.source === "url") {
        await outbound.authorize();
        registered = await api.registerURLModel({ source_url: v.source_url!, source_id: v.source_id, name: v.name });
      }
      else {
        let metadata: Awaited<ReturnType<typeof fetchHuggingFaceMetadata>> | undefined;
        if (canReadSources && v.source === "huggingface" && !manualSeed?.offline && !fromCatalog) {
          // Only what the browser really read is sent as browser metadata; when
          // it reads nothing the server reads (and says so if it cannot).
          try {
            metadata = await fetchHuggingFaceMetadata(v.source_id!, v.revision || "main");
          } catch {
            metadata = undefined;
          }
        }
        registered = await api.createModel({
          source: v.source!,
          source_id: v.source_id!,
          // Pin the commit the browser saw when no revision was asked for.
          revision: manualSeed?.revision ?? (v.revision || metadata?.sha || ""),
          // An untouched manual name stays undefined and is omitted on the wire.
          name: fromCatalog ? (v.name?.trim() || v.source_id!) : v.name!,
          readme: metadata?.readme,
          config_raw: metadata?.config_raw,
          weight_bytes: metadata?.weight_bytes,
          logo_data: metadata?.logo_data,
          ...(metadata ? { browser_metadata: true } : {}),
          ...(forceRepository ? { force: true } : {}),
        });
      }
      if (fromCatalog) message.success(t("catalog.success", {id:v.source_id}));
      else message.success(t("register.registered"));
      // Registered without metadata: say why (the management node's rules
      // or reach), so the operator knows where to look.
      if (registered?.metadata_notice) message.warning(productMessageText((key, options) => i18n.t(key, { ns: "common", ...options }), registered.metadata_notice), 8);
      if (registered?.registration_findings?.length) message.warning(<span style={{ whiteSpace: "pre-wrap" }}>{`${t("register.inspectionWarning")}\n${modelDirFindingsText(t, registered.registration_findings)}`}</span>, 10);
      reset();
      onDone();
    } catch (e) {
      if (e instanceof APIError && e.code === "MODEL_SOURCE_ID_TAKEN" && v.source === "local") {
        form.setError("source_id", { message: t("register.chooseAnotherID") });
      } else if (e instanceof APIError && sourceLacksIt.has(e.code)) setRefusal(e);
      else if (e instanceof APIError && e.code === "MODEL_ALREADY_REGISTERED" && typeof e.params?.id === "number") setTaken(e);
      else if (fromCatalog) setRegistrationError((e as Error).message || t("catalog.tryLater"));
      else if (v.source === "local") refuse(e);
      else message.error(t("register.failed", { detail: (e as Error).message }));
    } finally {
      running.current = false;
      setSubmitting(false);
    }
  };
  const okText = source === "local" && force ? t("register.forceConfirm") : t(previewSources.has(source ?? "") && !parsed ? "register.parsePreview" : "register.confirm");
  const filled = (text: string) => ({ validate: (value?: string) => !!value?.trim() || text });
  const busy = submitting || previewing;
  const parsedFacts = (parsed: LocalModelPreview | URLModelPreview, more: Fact[]): Fact[] => [
    { key: "architecture", label: t("detail.architecture"), value: parsed.arch || t("unrecognized") },
    { key: "precision", label: t("detail.precision"), value: parsed.precision || t("unrecognized") },
    { key: "context", label: t("register.context"), value: parsed.context_length?.toLocaleString() || t("unrecognized") },
    { key: "size", label: t("register.directorySize"), value: formatBytes(parsed.weight_bytes) },
    ...more,
    { key: "modalities", label: t("column.inputModalities"), wide: true, value: <Modalities values={parsed.input_modalities} /> },
  ];
  const [sourceOpen, setSourceOpen] = useState(false);
  const sourceLocked = !!localDirectory || fromCatalog || busy || !open;
  if (sourceLocked && sourceOpen) setSourceOpen(false);
  return <TaskDialog open={open} title={t("action.register")} width={previewSources.has(source ?? "") ? 720 : 520} busy={busy} locked={submitting}
    okText={okText} cancelText={t("action.cancel")} onOk={() => void submit()} onClose={() => { reset(); onClose(); }}>
    <form noValidate className="flex min-w-0 flex-col gap-4" onSubmit={(event) => event.preventDefault()}>
      <FormField control={control} name="source" required label={t("column.source")} rules={filled(t("register.sourceRequired"))}>
        {({ value, onChange, ...field }) => <Select value={value ?? ""} disabled={sourceLocked}
          open={sourceOpen} onOpenChange={setSourceOpen}
          onValueChange={(next) => { if (next !== value) { onChange(next); changed("source"); } }}>
          <SelectTrigger {...field} placeholder={t("register.chooseSource")} wrapperClassName="w-full min-w-0" className="w-full min-w-0" />
          <SelectContent>
            <SelectItem value="huggingface">Hugging Face</SelectItem>
            <SelectItem value="modelscope">ModelScope</SelectItem>
            <SelectItem value="url">{t("source.url")}</SelectItem>
            <SelectItem value="local" disabled={!canReadNodes && !localDirectory}>{t("register.localPath")}</SelectItem>
          </SelectContent>
        </Select>}
      </FormField>
      {source === "local" ? <>
        {localStorages.choose && <Labeled label={t("register.storage")}><PlaceSelect label={t("register.storage")} value={effectiveStorageId} disabled={busy} onChange={(id) => { setStorageId(id); dropPreview(); }} options={localStorages.options.map((s) => ({ value: s.id, label: s.name }))} /></Labeled>}
        <FormField control={control} name="node_uuid" required label={t("detail.node")} rules={filled(t("register.nodeRequired"))}>
          {({ onChange, ...field }) => <NodePicker {...field} style={{ width: "100%" }} onChange={(value) => { if (value === field.value) return; onChange(value); changed("node_uuid"); }} disabled={!!localDirectory} placeholder={t("register.selectOnlineNode")} aria-label={t("detail.node")} filter={{ state: ["online"] }} notFoundContent={t("download.noOnlineNodes")} />}
        </FormField>
        <FormField control={control} name="path" required label={t("register.modelDirectory")} description={t("register.modelDirectoryHelp")} rules={filled(t("register.modelDirectoryRequired"))}>
          {({ onChange, value, ...field }) => <Input {...field} value={value ?? ""} onChange={(event) => { onChange(event); changed("path"); }} readOnly={!!localDirectory} placeholder="/models/Qwen/Qwen3-8B" />}
        </FormField>
      </> : source === "url" ? <>
        <FormField control={control} name="source_url" required label={t("register.directoryURL")} description={t("register.directoryURLHelp")} rules={filled(t("register.directoryURLRequired"))}>
          {({ onChange, value, ...field }) => <Input {...field} value={value ?? ""} onChange={(event) => { onChange(event); changed("source_url"); }} placeholder="https://hf-mirror.example.com/Qwen/Qwen3-0.6B" onKeyDown={onEnter(() => void previewURL())} />}
        </FormField>
        <OutboundHostAccess access={canConfigure ? outbound : { ...outbound, enabled: open, admin: false }} />
        <Button variant="secondary" className="self-start" loading={previewing} disabled={busy} onClick={() => void previewURL()}>{t("register.parseDirectory")}</Button>
      </> : <>
        <FormField control={control} name="source_id" required label={t("column.sourceID")} rules={filled(providers("config.fieldRequired", { field: t("column.sourceID") }))}>
          {({ onChange, value, ...field }) => <Input {...field} value={value ?? ""} onChange={(event) => { onChange(event); changed("source_id"); }} readOnly={fromCatalog} placeholder="Qwen/Qwen3-8B" />}
        </FormField>
        <Accordion type="single" collapsible>
          <AccordionItem value="advanced">
            <AccordionTrigger className="px-0">{t("register.advanced")}</AccordionTrigger>
            <AccordionContent>
              <FormField control={control} name="revision" label={t("detail.revision")} description={t("register.revisionNote")}>
                {({ onChange, value, ...field }) => <Input {...field} value={value ?? ""} onChange={(event) => { onChange(event); changed("revision"); }} readOnly={fromCatalog} placeholder={t("register.revisionPlaceholder")} />}
              </FormField>
            </AccordionContent>
          </AccordionItem>
        </Accordion>
      </>}
      {source === "local" && problem && <Notice tone={problem.rejected ? "warning" : "danger"} title={t(problem.rejected ? "register.inspectionWarning" : "register.failedTitle")}><div style={{ whiteSpace: "pre-wrap" }}>{problem.text}</div></Notice>}
      {source === "local" && problem?.forceable && <div className="flex items-center gap-1"><label className="flex items-center gap-2"><Checkbox checked={force} onCheckedChange={setForce} />{t("register.forceDirectory")}</label><HelpTip content={t("register.forceHelp")} /></div>}
      {source === "local" && preview && <Notice tone="success" title={preview.rank_count ? t("register.localRanks", { count: preview.rank_count }) : t("register.localParsed")}><Facts framed={false} columns={2} items={[{ key: "path", label: t("register.path"), value: preview.path, wide: true }, ...parsedFacts(preview, [])]} /></Notice>}
      {source === "url" && urlPreview && <Notice tone="success" title={t("register.urlParsed")}><Facts framed={false} columns={2} items={[{ key: "url", label: t("register.directoryURLLabel"), value: urlPreview.source_url, wide: true },
        ...parsedFacts(urlPreview, [{ key: "files", label: t("register.fileCount"), value: urlPreview.files_count, wide: true }])]} /></Notice>}
      {previewSources.has(source ?? "") && parsed && <>
        <FormField control={control} name="source_id" required label={t("register.modelID")} rules={filled(providers("config.fieldRequired", { field: t("register.modelID") }))}>
          {({ onChange, value, ...field }) => <Input {...field} value={value ?? ""} onChange={(event) => { onChange(event); changed("source_id"); }} onKeyDown={onEnter(() => void submit())} />}
        </FormField>
        {idHint && <Notice tone="info" title={productMessageText((key, options) => i18n.t(key, { ns: "common", ...options }), idHint)}
          action={suggestedID && <Button variant="secondary" size="sm" onClick={() => { fill({ source_id: suggestedID }); setIDHintOpen(false); }}>{t("register.useSuggestedID", { id: suggestedID })}</Button>} />}
        {source === "local" && preview?.readme && <ReadmeBox title={t("register.readmePreview", { truncated: preview.readme_truncated ? t("register.truncatedSuffix") : "" })} content={preview.readme} className="max-h-55" />}
      </>}
      <FormField control={control} name="name" label={t("column.name")}>
        {({ onChange, value, ...field }) => <Input {...field} value={value ?? ""} onChange={(event) => { onChange(event); changed("name"); }} placeholder={t("register.displayNamePlaceholder")} />}
      </FormField>
      {refusal && <Notice tone="danger" title={apiErrorText((key, options) => i18n.t(key, { ns: "common", ...options }), refusal)}
        action={<Button variant="secondary" size="sm" disabled={submitting} onClick={() => void submit(true)}>{t("register.force")}</Button>} />}
      {taken && <Notice tone="warning" title={apiErrorText((key, options) => i18n.t(key, { ns: "common", ...options }), taken)}
        action={<Link to={`/models?detail=${taken.params?.id}`} onClick={() => { reset(); onClose(); }}>{t("register.openExisting")}</Link>} />}
      {registrationError && <Notice tone="danger" title={t("catalog.registerFailed")}>{registrationError} {t("catalog.savedName")}</Notice>}
      {submitting && !fromCatalog && !manualSeed?.offline && (source === "huggingface" || source === "modelscope") && (
        <Notice tone="info" title={t("register.fetchingMetadata", { source: source === "huggingface" ? "Hugging Face" : "ModelScope" })} />
      )}
    </form>
  </TaskDialog>;
}
