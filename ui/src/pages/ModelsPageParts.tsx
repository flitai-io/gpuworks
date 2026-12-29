import { Badge } from "../components/ui/badge";
import { Card as ZeronCard, CardHeader, CardAction, CardTitle, CardFooter } from "../components/ui/card";
import { Button } from "../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../components/ui/dialog";
import { Input } from "../components/ui/input";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "../components/ui/table";
import { Tooltip } from "../components/ui/tooltip";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { Facts } from "../ui-kit/Facts";
import { FramedTable } from "../ui-kit/FramedTable";
import { Combobox, ComboboxChip, ComboboxChips, ComboboxChipsInput, ComboboxContent, ComboboxEmpty, ComboboxItem, ComboboxList, useComboboxAnchor } from "../components/ui/combobox";
import { keepChoiceOnEscape, selectOnTab } from "../ui-kit/comboboxKeys";
import { MultiSelect } from "../ui-kit/MultiSelect";
import { IconAction } from "./models/IconAction";
import { DeployIcon, DownloadIcon, FolderAddIcon } from "./models/icons";
import { PlaceSelect } from "./models/PlaceSelect";
import { TaskDialog, useLast } from "./models/TaskDialog";
import { formatDate } from "../i18n/datetime";
import { useTranslation } from "react-i18next";
import ModelSourceIDField from "./models/ModelSourceIDField";
import {
  api,
  type FSEntry,
  type Model,
  type ModelCore,
} from "../api";
import { isModelFileReady } from "../storageTypes";
import { HelpTip } from "../ui-kit/HelpTip";
import { Notice } from "../ui-kit/Notice";
import { message } from "../ui-kit/feedback";
import { Checkbox } from "../components/ui/checkbox";
import { directoryRejected, forceableRefusal, localRegistrationErrorText, modelDirFindingsText } from "./models/localRegistrationError";
import AIAssistant from "../components/AIAssistant";
import MarkdownContent from "../components/MarkdownContent";
import { formatBytes } from "../format";
import ModelMetadataRefreshAction from "./models/ModelMetadataRefreshAction";
import { hasUnpinnedLocalCopy } from "./models/unpinnedRevision";
import { ModelFilesSection } from "./models/ModelFilesSection";
import { useLocalStorageChoice } from "./models/useStorages";
export { DownloadModal } from "./models/ModelDownloadModal";
import { inputModalitiesOf, inputModalityTypes, operationLabelKey, operationTypes, operationTypesOf } from "../modelInference";
import type { OperationType } from "../inferenceApi";
import { nodeDisplayName } from "../nodeDisplay";
import { manifestGrants, useConsoleActions } from "../extensions/featureAccess";
import NodePicker from "../nodes/NodePicker";

export const sourceLabel: Record<string, string> = {
  huggingface: "source.huggingface",
  modelscope: "source.modelscope",
  local: "source.local",
  url: "source.url",
};

export function ModelSourceTag({ source }: { source: string }) {
  const { t } = useTranslation("models");
  const short = source === "huggingface" ? "HF" : source === "modelscope" ? "MS" : source === "url" ? "URL" : sourceLabel[source] ? t(sourceLabel[source]) : source;
  const tone = source === "huggingface" ? "amber" : source === "modelscope" ? "blue" : source === "url" ? "indigo" : "gray";
  return <Badge size="sm" color={tone}>{short}</Badge>;
}

export const modalityLabel: Record<string, { labelKey: string; color: "blue" | "pink" | "cyan" | "purple" }> = {
  text: { labelKey: "modality.text", color: "blue" },
  image: { labelKey: "modality.image", color: "pink" },
  audio: { labelKey: "modality.audio", color: "cyan" },
  video: { labelKey: "modality.video", color: "purple" },
};


export function Modalities({ values, badge = false }: { values?: string[]; badge?: boolean }) {
  const { t } = useTranslation("models");
  if (!values?.length) return <span className="text-fg-muted">—</span>;
  return (
    <span className="inline-flex flex-wrap gap-1">
      {values.map((value) => {
        const visual = modalityLabel[value];
        const label = visual ? t(visual.labelKey) : value;
        return <Badge key={value} size="sm" color={badge ? "gray" : visual?.color ?? "gray"}>{label}</Badge>;
      })}
    </span>
  );
}

/** When the model was published at its source: the repository's creation, else its last update. */
export function modelPublishedAt(model: Pick<Model, "origin_created_at" | "origin_updated_at">): string | undefined {
  return model.origin_created_at || model.origin_updated_at;
}

export function modelDate(value?: string): string {
  if (!value) return "—";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? "—" : formatDate(date);
}

function modelInitial(model: Model): string {
  return (model.name || model.source_id || "M").trim().charAt(0).toUpperCase() || "M";
}

export function ModelLogo({ model, size = "default" }: { model: ModelCore; size?: "default" | "small" }) {
  const [failed, setFailed] = useState(false);
  useEffect(() => setFailed(false), [model.id, model.logo_path]);
  const className = `model-tile-logo${size === "small" ? " model-tile-logo-small" : ""}`;
  return (
    <span className={className} aria-hidden="true">
      {model.logo_path && !failed ? (
        <img src={`/api/v1/models/${model.id}/logo?v=${encodeURIComponent(model.logo_path)}`} alt="" onError={() => setFailed(true)} />
      ) : (
        <span className="model-logo-fallback">{modelInitial(model)}</span>
      )}
    </span>
  );
}

export function ModelTile({
  model,
  canDistribute,
  canDelete,
  canDeploy,
  canAsk,
  onOpen,
  onDownload,
  onCopy,
  onRegisterPath,
  onDelete,
}: {
  model: ModelCore;
  canDistribute: boolean;
  canDelete: boolean;
  canDeploy: boolean;
  canAsk: boolean;
  onOpen: () => void;
  onDownload: () => unknown;
  onCopy: () => unknown;
  onRegisterPath: () => unknown;
  onDelete: () => void;
}) {
  const { t } = useTranslation("models");
  return <ModelTileFrame onOpen={onOpen} name={model.name || model.source_id} logo={<ModelLogo model={model} />}
    tags={<>{operationTypesOf(model.operations).slice(0, 2).map((value) => <Badge size="sm" color="blue" key={value}>{t(operationLabelKey[value])}</Badge>)}
            {inputModalitiesOf(model.input_modalities).slice(0, 2).map((value) => <Badge size="sm" key={value}>{modalityLabel[value] ? t(modalityLabel[value].labelKey) : value}</Badge>)}</>}
    actions={<>{canDeploy && <IconAction label={t("action.deployInferenceTemplate")} icon={DeployIcon} onAction={() => location.assign(`/deploy?model=${model.id}`)} />}
          {canDistribute && model.source !== "local" && <IconAction label={t("action.downloadToNode")} icon={DownloadIcon} onAction={onDownload} />}
          {canDistribute && <IconAction label={t("action.copyTo")} icon={ConsoleIcon.copy} onAction={onCopy} />}
          {canDistribute && <IconAction label={t("action.registerNodePath")} tip={t("action.registerExistingPath")} icon={FolderAddIcon} onAction={onRegisterPath} />}
          {canDelete && <IconAction label={t("action.deleteModel")} icon={ConsoleIcon.delete} danger onAction={onDelete}
            confirm={{ title: t("delete.confirm", { name: model.name || model.source_id }), description: t("delete.tileDescription"), confirmText: t("action.delete"), cancelText: t("action.cancel"), destructive: true }} />}
          {canAsk && <AIAssistant task="model.fit" subject={{ kind: "model", id: model.id, label: model.name || model.source_id }} buttonText="" buttonType="link" buttonSize="small" />}</>}
    footer={<><ModelSourceTag source={model.source} />
        <span className="model-tile-divider" />
        <span>{model.weight_gib ? `${model.weight_gib.toFixed(1)} GiB` : t("unknownSize")}</span>
        <span className="model-tile-divider" />
        <span>{modelDate(model.created_at)}</span></>} />;
}

export function ModelTileFrame({name, logo, tags, actions, footer, onOpen}: {
  name: string; logo: ReactNode; tags: ReactNode; actions: ReactNode; footer: ReactNode; onOpen?: () => void;
}) {
  return (
    <ZeronCard className="repository-model-card h-full min-w-0 border border-border-subtle" label={name} onClick={onOpen}>
      <CardHeader>
        <div className="flex min-w-0 items-center gap-3">
          {logo}
          <div className="min-w-0">
            <CardTitle title={name} className="max-w-full break-all">{name}</CardTitle>
            <div className="flex flex-wrap gap-1 text-label text-fg-muted">{tags}</div>
          </div>
        </div>
        <CardAction className="flex flex-wrap items-center justify-end">{actions}</CardAction>
      </CardHeader>
      <CardFooter className="pointer-events-none mt-auto gap-2 text-label text-fg-muted">{footer}</CardFooter>
    </ZeronCard>
  );
}

/** A model's README in a frame that scrolls by itself, by keyboard too. */
export function ReadmeBox({ title, content, className }: { title: string; content: string; className: string }) {
  return <div role="region" aria-label={title} tabIndex={0} className={`shrink-0 overflow-auto rounded-lg border border-border ${className}`}>
    <div className="border-b border-border-subtle px-3 py-2 font-semibold text-fg-default">{title}</div>
    <div className="p-3"><MarkdownContent content={content} allowHtml /></div>
  </div>;
}

export function ModelDetailModal({
  model: current,
  onClose,
  focusFiles,
  onDownload,
  onCopy,
  onRegisterPath,
  onChanged,
}: {
  model: Model | null;
  onClose: () => void;
  /** Scrolls to the files section once the dialog shows (opened from the list's presence cell). */
  focusFiles?: boolean;
  onDownload: (model: Model) => void;
  onCopy: (model: Model) => void;
  onRegisterPath: (model: Model) => void;
  onChanged: (model?: Model) => void;
}) {
  const { t } = useTranslation("models");
  // The closing dialog keeps what it showed until it is gone.
  const model = useLast(current);
  const modelId = current?.id;
  const { actions } = useConsoleActions();
  const canUpdate = actions.has("models.update");
  const canDistribute = actions.has("models.distribute");
  const displayName = model?.name || model?.source_id;
  useEffect(() => {
    if (!focusFiles || modelId == null) return;
    // The dialog body mounts with the open animation; wait a frame for it.
    const timer = setTimeout(() => document.getElementById("model-files")?.scrollIntoView({ block: "start", behavior: "smooth" }), 120);
    return () => clearTimeout(timer);
  }, [focusFiles, modelId]);
  const modalityAnchor = useComboboxAnchor();
  const modalityName = (value: string) => modalityLabel[value] ? t(modalityLabel[value].labelKey) : value;
  const [selectedOperations, setSelectedOperations] = useState<OperationType[]>([]);
  const [selectedInputModalities, setSelectedInputModalities] = useState<string[]>([]);
  const [savingInferenceConfig, setSavingInferenceConfig] = useState(false);
  const saving = useRef(false);
  // The models list is polled while downloads run, so model.operations and
  // model.input_modalities arrive as fresh array instances on every refresh.
  // Depend on their content, and never overwrite an in-progress edit: only
  // adopt the server value when switching models or when the selection is
  // still the previously loaded (clean) value.
  const serverOperations = operationTypesOf(model?.operations);
  const serverInputModalities = inputModalitiesOf(model?.input_modalities);
  const serverOperationsKey = serverOperations.join(",");
  const serverInputModalitiesKey = serverInputModalities.join(",");
  const loadedInferenceConfig = useRef<{ id?: number; operations: string; inputModalities: string }>({ operations: "", inputModalities: "" });
  useEffect(() => {
    const prev = loadedInferenceConfig.current;
    loadedInferenceConfig.current = { id: modelId, operations: serverOperationsKey, inputModalities: serverInputModalitiesKey };
    const sameModel = canUpdate && prev.id === modelId;
    setSelectedOperations((chosen) => (sameModel && chosen.join(",") !== prev.operations ? chosen : serverOperations));
    setSelectedInputModalities((chosen) => (sameModel && chosen.join(",") !== prev.inputModalities ? chosen : serverInputModalities));
    // serverOperations/serverInputModalities are fully described by their keys.
  }, [modelId, serverOperationsKey, serverInputModalitiesKey, canUpdate]);
  const saveInferenceConfig = async () => {
    if (!model || !canUpdate || saving.current) return;
    saving.current = true;
    setSavingInferenceConfig(true);
    try {
      const updated = await api.updateModelInferenceConfig(model.id, selectedOperations.map((type) => ({ type })), selectedInputModalities);
      message.success(t("detail.message.inferenceConfigUpdated"));
      onChanged(updated);
    } catch (e) {
      message.error(t("detail.message.inferenceConfigFailed", { detail: (e as Error).message }));
    } finally {
      saving.current = false;
      setSavingInferenceConfig(false);
    }
  };

  return (
    <Dialog open={!!current} onOpenChange={(next) => { if (!next && !savingInferenceConfig) onClose(); }}>
      {model && <DialogContent nestedBackdrop closeButtonLabel={t("action.close")} closeButtonDisabled={savingInferenceConfig} style={{ width: "min(848px, calc(100vw - 32px))" }} className="model-detail-modal flex max-w-none flex-col">
        <DialogHeader className="shrink-0"><DialogTitle>{t("detail.title")}</DialogTitle></DialogHeader>
        <div className="-mx-1 min-h-0 flex-1 overflow-y-auto px-1 pb-1">
          <div className="model-detail-heading flex flex-col gap-2">
            <div className="flex items-center gap-3">
              <ModelLogo model={model} />
              <div className="min-w-0">
                <h4 className="m-0 text-title font-semibold text-fg-default">{displayName}</h4>
                <div className="text-fg-muted" title={t("column.sourceID")}>
                  <ModelSourceIDField editable={canUpdate} key={model.id} model={model} onChanged={onChanged} />
                </div>
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <div className="model-detail-specs">
                <Badge>{t("detail.contextLength")} <span>{model.context_length ? model.context_length.toLocaleString() : t("unrecognized")}</span></Badge>
                <Badge>{t("column.weight")} <span>{model.weight_gib ? `${model.weight_gib.toFixed(1)} GiB` : "—"}</span></Badge>
                <Badge>{t("detail.precision")} <span>{model.precision || t("unrecognized")}</span></Badge>
              </div>
              {canUpdate && model.source !== "local" && (
                <ModelMetadataRefreshAction key={model.id} model={model} onChanged={onChanged} />
              )}
            </div>
          </div>
          <Facts columns={2} items={[
            { key: "source", label: t("column.source"), value: sourceLabel[model.source] ? t(sourceLabel[model.source]) : model.source },
            { key: "architecture", label: t("detail.architecture"), value: model.arch || t("unrecognized") },
            { key: "originCreated", label: t("detail.originCreatedAt"), value: modelDate(modelPublishedAt(model)) },
            { key: "originUpdated", label: t("detail.originUpdatedAt"), value: modelDate(model.origin_updated_at) },
            { key: "created", label: t("detail.createdAt"), value: modelDate(model.created_at) },
            { key: "files", label: t("files.count"), value: (model.nodes ?? []).filter((item) => !item.cache && isModelFileReady(item.state)).length + (model.storages ?? []).filter((item) => isModelFileReady(item.state)).length },
            { key: "revision", label: t("detail.requestedRevision"), value: <span className="inline-flex flex-wrap items-center gap-2">
              {model.revision || t("detail.defaultBranch")}
              {hasUnpinnedLocalCopy(model) && <Tooltip content={t("detail.unpinnedHint")}><Badge size="sm" status="warning" tabIndex={0}>{t("detail.unpinned")}</Badge></Tooltip>}
            </span> },
          ]} />
          <div className="model-detail-inference-form">
            <div className="flex min-w-0 flex-col gap-1.5">
              <label className="text-body font-medium" htmlFor="model-detail-operations">{t("column.operations")}</label>
              <MultiSelect id="model-detail-operations"
                aria-label={t("detail.operations")}
                disabled={!canUpdate}
                value={selectedOperations}
                onChange={(values) => setSelectedOperations(values as OperationType[])}
                options={operationTypes.map((value) => ({ value, label: t(operationLabelKey[value]) }))}
                placeholder={t("detail.operationsPlaceholder")}
                clearable={false}
              />
            </div>
            <div className="flex min-w-0 flex-col gap-1.5">
              <label className="text-body font-medium" htmlFor="model-detail-modalities">{t("column.inputModalities")}</label>
              <Combobox<string, true> multiple disabled={!canUpdate} autoHighlight items={[...inputModalityTypes]} value={selectedInputModalities}
                onValueChange={setSelectedInputModalities} itemToStringLabel={modalityName}
                filter={(key, query) => [key, modalityName(key)].some((name) => name.toLowerCase().includes(query.trim().toLowerCase()))}>
                <ComboboxChips ref={modalityAnchor} className="w-full min-w-0">
                  {selectedInputModalities.map((key) => <ComboboxChip key={key} removeAriaLabel={t("common:picker.remove", { name: modalityName(key) })}>{modalityName(key)}</ComboboxChip>)}
                  <ComboboxChipsInput id="model-detail-modalities" aria-label={t("detail.inputModalities")} onKeyDown={event => { keepChoiceOnEscape(event); selectOnTab(event); }}
                    placeholder={selectedInputModalities.length ? undefined : t("detail.inputModalitiesPlaceholder")} />
                </ComboboxChips>
                <ComboboxContent anchor={modalityAnchor}>
                  <ComboboxEmpty>{t("common:dataTable.empty")}</ComboboxEmpty>
                  <ComboboxList>{(key: string) => <ComboboxItem key={key} value={key}>{modalityName(key)}</ComboboxItem>}</ComboboxList>
                </ComboboxContent>
              </Combobox>
            </div>
            {canUpdate && <Button variant="secondary" className="justify-self-start" loading={savingInferenceConfig} disabled={savingInferenceConfig} onClick={() => void saveInferenceConfig()}>{t("action.save")}</Button>}
          </div>
          <ModelFilesSection model={model} onChanged={onChanged} />
          {model.readme && <ReadmeBox title="README" content={model.readme} className="mt-4 max-h-90" />}
        </div>
        <DialogFooter className="shrink-0 flex-wrap">
          <Button variant="ghost" disabled={savingInferenceConfig} onClick={onClose}>{t("action.close")}</Button>
          {actions.has("deployments.create") && <Button variant="secondary" disabled={savingInferenceConfig} leadingIcon={DeployIcon} onClick={() => location.assign(`/deploy?model=${model.id}`)}>{t("action.deployInferenceTemplate")}</Button>}
          {canDistribute && <Button variant="secondary" disabled={savingInferenceConfig} leadingIcon={FolderAddIcon} onClick={() => onRegisterPath(model)}>{t("action.registerPath")}</Button>}
          {canDistribute && <Button variant="secondary" disabled={savingInferenceConfig} leadingIcon={ConsoleIcon.copy} onClick={() => onCopy(model)}>{t("action.copyTo")}</Button>}
          {canDistribute && model.source !== "local" && <Button disabled={savingInferenceConfig} leadingIcon={DownloadIcon} onClick={() => onDownload(model)}>{t("action.downloadToNode")}</Button>}
        </DialogFooter>
      </DialogContent>}
    </Dialog>
  );
}

export function RegisterPathModal({ model: current, onClose, onDone }: { model: Model | null; onClose: () => void; onDone: () => void }) {
  const { t } = useTranslation("models");
  const model = useLast(current);
  const { manifest } = useConsoleActions();
  const canReadNodes = manifestGrants(manifest, "nodes.read");
  const [nodeUuid, setNodeUuid] = useState<string>();
  const [path, setPath] = useState("");
  const [entries, setEntries] = useState<FSEntry[]>([]);
  const [listing, setListing] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const running = useRef(false);
  const [force, setForce] = useState(false);
  // Why the directory was refused; forcing is offered only when the server
  // says it would register the directory.
  const [problem, setProblem] = useState<{ text: string; rejected: boolean; forceable: boolean } | null>(null);
  const [storageId, setStorageId] = useState<number>();
  const localStorages = useLocalStorageChoice(!!current);
  useEffect(() => { setStorageId(localStorages.defaultId); }, [localStorages.defaultId]);
  // Which listing is shown: the answer of a node since changed is dropped.
  const listRequest = useRef(0);
  const dropListing = () => { listRequest.current++; setListing(false); setEntries([]); };
  const reset = () => { dropListing(); setForce(false); setProblem(null); setNodeUuid(undefined); setPath(""); setStorageId(localStorages.defaultId); };
  const list = async () => {
    if (!canReadNodes || !nodeUuid || !path) return;
    const request = ++listRequest.current;
    setListing(true);
    try { const res = await api.nodeFSList(nodeUuid, path); if (request === listRequest.current) setEntries(res.items); }
    catch (e) { if (request === listRequest.current) message.error(t("path.listFailed", { detail: (e as Error).message })); }
    finally { if (request === listRequest.current) setListing(false); }
  };
  const submit = async () => {
    if (!model || !canReadNodes || !nodeUuid || !path || running.current) return;
    running.current = true;
    setSubmitting(true);
    try {
      const result = force ? await api.registerModelPath(model.id, nodeUuid, path, localStorages.choose ? storageId : undefined, true) : await (localStorages.choose && storageId ? api.registerModelPath(model.id, nodeUuid, path, storageId) : api.registerModelPath(model.id, nodeUuid, path));
      if (result?.registration_findings?.length) message.warning(<span style={{ whiteSpace: "pre-wrap" }}>{`${t("register.inspectionWarning")}\n${modelDirFindingsText(t, result.registration_findings)}`}</span>, 10);
      message.success(t("path.registered"));
      reset();
      onDone();
    } catch (e) {
      const forceable = forceableRefusal(e);
      setProblem({ text: localRegistrationErrorText(t, e), rejected: directoryRejected(e), forceable });
      if (!forceable) setForce(false);
    } finally {
      running.current = false;
      setSubmitting(false);
    }
  };
  return <TaskDialog open={!!current} title={t("path.title", { name: model?.name || model?.source_id || "" })} width={680} busy={submitting}
    okText={t(force ? "register.forceConfirm" : "path.register")} cancelText={t("action.cancel")} okDisabled={!canReadNodes || !nodeUuid || !path}
    onOk={() => void submit()} onClose={() => { reset(); onClose(); }}>
    {localStorages.choose && <PlaceSelect label={t("register.storage")} value={storageId} onChange={setStorageId} options={localStorages.options.map((s) => ({ value: s.id, label: s.name }))} />}
    {canReadNodes && <NodePicker style={{ width: "100%" }} aria-label={t("detail.node")} placeholder={t("register.selectOnlineNode")} value={nodeUuid} onChange={(v) => { setForce(false); setProblem(null); setNodeUuid(Array.isArray(v) ? v[0] : v); dropListing(); }} filter={{ state: ["online"] }} optionLabel={(n) => `${nodeDisplayName(n)} · ${t("download.gpuCount", { count: n.gpu_count })}`} notFoundContent={t("download.noOnlineNodes")} />}
    <div className="flex w-full items-center gap-2">
      <Input className="min-w-0 flex-1" aria-label={t("register.modelDirectory")} value={path} onChange={(e) => { setForce(false); setProblem(null); setPath(e.target.value); }} placeholder="/models/Qwen/Qwen3-8B" />
      <Button variant="secondary" loading={listing} onClick={() => void list()} disabled={!canReadNodes || !nodeUuid || !path || listing}>{t("path.listDirectory")}</Button>
    </div>
    {problem && <Notice tone={problem.rejected ? "warning" : "danger"} title={t(problem.rejected ? "register.inspectionWarning" : "register.failedTitle")}><div style={{ whiteSpace: "pre-wrap" }}>{problem.text}</div></Notice>}
    {problem?.forceable && <div className="flex items-center gap-1"><label className="flex items-center gap-2"><Checkbox checked={force} onCheckedChange={setForce} />{t("register.forceDirectory")}</label><HelpTip content={t("register.forceHelp")} /></div>}
    {entries.length > 0 && <FramedTable containerClassName="shrink-0">
      <TableHeader><TableRow><TableHead>{t("column.name")}</TableHead><TableHead className="w-24">{t("path.type")}</TableHead><TableHead className="w-32">{t("detail.size")}</TableHead></TableRow></TableHeader>
      <TableBody>{entries.map((entry) => <TableRow key={entry.name}>
        <TableCell className="[overflow-wrap:anywhere]">{entry.is_dir ? `${entry.name}/` : entry.name}</TableCell>
        <TableCell>{t(entry.is_dir ? "path.directory" : "path.file")}</TableCell>
        <TableCell>{entry.is_dir ? "—" : formatBytes(entry.size)}</TableCell>
      </TableRow>)}</TableBody>
    </FramedTable>}
  </TaskDialog>;
}
