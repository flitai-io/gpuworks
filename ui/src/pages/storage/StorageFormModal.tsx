import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { RadioGroup, RadioItem } from "../../components/ui/radio-group";
import { WizardSteps } from "../../ui-kit/WizardSteps";
import { Facts } from "../../ui-kit/Facts";
import { Notice } from "../../ui-kit/Notice";
import { message } from "../../ui-kit/feedback";
import { api, type Node } from "../../api";
import { APIError } from "../../apiError";
import { STORAGE_TYPES, storageTypeInfo, type Storage, type StorageDefaults, type StorageProbeResult, type StorageType } from "../../storageTypes";
import { storageErrorText, storageTypeLabel } from "../../storageDisplay";
import StorageProbePanel from "./StorageProbePanel";
import StorageCacheDraftTable from "./StorageCacheDraftTable";
import StorageCachePolicyFields from "./StorageCachePolicyFields";
import { formatBytes } from "../../format";
import StorageTargetsEditor from "./StorageTargetsEditor";
import { useStorageCachePreview } from "./useStorageCachePreview";
import {
  buildCreateRequest, buildPatchRequest, buildProbeRequest, emptyForm, formFromStorage,
  probeNodeOf, probeSignature, validateForm, type StorageFormValues,
} from "./storageForm";

type ProbeState =
  | { status: "idle" }
  | { status: "running" }
  | { status: "done"; result: StorageProbeResult; signature: string }
  | { status: "error"; message: string };

const wizardSteps = ["basic", "scope", "cache", "confirm"] as const;

/**
 * Add or edit a storage. The type is chosen first and the form follows it. A
 * network storage must pass a trial mount before it can be saved; a result
 * that is only readable saves as read-only (disabled).
 */
export default function StorageFormModal({ open, storage, preset, nodes, onClose, onSaved }: {
  open: boolean;
  /** Set to edit that storage; absent to add one. */
  storage?: Storage | null;
  /** What a new storage's form starts with, as another page suggests it (a Slurm cluster's NAS). */
  preset?: Partial<StorageFormValues>;
  nodes: Node[];
  onClose: () => void;
  onSaved: (saved: Storage) => void;
}) {
  const { t } = useTranslation("storage");
  const { t: tCommon } = useTranslation("common");
  const editing = !!storage;
  const preview = useStorageCachePreview(open, storage);
  const [values, setValues] = useState<StorageFormValues>(() => emptyForm());
  const [baseline, setBaseline] = useState<StorageFormValues>(() => emptyForm());
  const [baselineUpdatedAt, setBaselineUpdatedAt] = useState<string>();
  const [step, setStep] = useState(0);
  const [probe, setProbe] = useState<ProbeState>({ status: "idle" });
  const [touched, setTouched] = useState(false);
  const [saving, setSaving] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);
  // The directories the server fills in for what the form leaves empty: shown
  // as placeholders, never sent.
  const [defaults, setDefaults] = useState<StorageDefaults | null>(null);
  useEffect(() => {
    if (!open || defaults) return;
    let alive = true;
    api.storageSettings().then((settings) => { if (alive) setDefaults(settings.defaults ?? null); }).catch(() => undefined);
    return () => { alive = false; };
  }, [open, defaults]);
  const named = (root?: string) => (root ? `${root}/${values.name.trim() || "<name>"}` : "");

  // The detail page refreshes its storage every few seconds: only opening the
  // form, or switching to another storage, starts it over, never a refresh.
  const storageId = storage?.id;
  const generation = useRef(0);
  useEffect(() => {
    if (!open) return;
    const initial = storage ? formFromStorage(storage) : { ...emptyForm(preset?.type), ...preset };
    setValues(initial);
    setBaseline(initial);
    setBaselineUpdatedAt(storage?.updated_at);
    setStep(0);
    setProbe({ status: "idle" });
    setTouched(false);
    setSaving(false);
    setSubmitError(null);
    // Requests already sent may still finish after cancel or switching resources.
    // Their server writes remain valid, but they no longer own this form session.
    return () => { generation.current += 1; };
  }, [open, storageId]);

  const patch = (next: Partial<StorageFormValues>) => setValues((current) => ({ ...current, ...next }));
  const errors = useMemo(() => validateForm(values, editing ? "edit" : "create"), [values, editing]);
  const hasErrors = Object.keys(errors).length > 0;
  const wizard = !editing && values.type === "nfs_cache";
  const network = storageTypeInfo(values.type).shared;
  const signature = useMemo(() => probeSignature(values), [values]);
  const probeCurrent = probe.status === "done" && probe.signature === signature;
  const probeOK = probeCurrent && probe.status === "done" && probe.result.ok;
  const mustProbe = !editing && network;
  const canSave = !saving && (!mustProbe || probeOK);
  const showError = (field: keyof typeof errors) => (touched && errors[field] ? t(`form.error.${errors[field]}`) : undefined);

  const runProbe = async () => {
    const currentGeneration = generation.current;
    setTouched(true);
    if (errors.name || errors.path || errors.export) return;
    setProbe({ status: "running" });
    try {
      const result = await api.probeStorage(buildProbeRequest(values));
      if (generation.current !== currentGeneration) return;
      setProbe({ status: "done", result, signature });
    } catch (e) {
      if (generation.current !== currentGeneration) return;
      setProbe({ status: "error", message: storageErrorText(t, e) });
    }
  };

  const save = async () => {
    const currentGeneration = generation.current;
    setTouched(true);
    if (hasErrors || !canSave || (wizard && step !== 3)) return;
    setSaving(true);
    setSubmitError(null);
    try {
      const changes = buildPatchRequest(values, baseline);
      if ((changes.targets || changes.all_nodes !== undefined) && baselineUpdatedAt) changes.expected_updated_at = baselineUpdatedAt;
      const saved = storage
        ? await api.updateStorage(storage.id, changes)
        : await api.createStorage(buildCreateRequest(values, probeNodeOf(values)));
      if (generation.current !== currentGeneration) return;
      if (!editing && !saved.enabled && network) message.warning(t("form.savedReadOnly", { name: saved.name }));
      else message.success(t(editing ? "form.updated" : "form.created", { name: saved.name }));
      onSaved(saved);
    } catch (e) {
      if (generation.current !== currentGeneration) return;
      const probeResult = e instanceof APIError && e.code === "STORAGE_PROBE_FAILED" ? (e.params?.probe as StorageProbeResult | undefined) : undefined;
      if (probeResult) setProbe({ status: "done", result: probeResult, signature });
      else setSubmitError(storageErrorText(t, e));
    } finally {
      if (generation.current === currentGeneration) setSaving(false);
    }
  };

  const next = () => {
    setTouched(true);
    const invalid = step === 0 ? errors.name || errors.export || errors.path : step === 1 ? errors.targets : errors.cachePath || errors.cacheMax || errors.overrides;
    if (!invalid) { setStep((current) => current + 1); setTouched(false); }
  };
  const defaultBytes = (values.cacheMaxGiB ?? 0) * 1024 ** 3;
  const defaultImpact = useMemo(() => {
    if (!preview.storage || values.cacheMaxGiB === baseline.cacheMaxGiB) return null;
    const targets = new Map(values.nodes.map((node) => [node.node_uuid, node]));
    const affected = (preview.storage.nodes.all ?? []).filter((node) => targets.get(node.node_uuid)?.cache_max_bytes == null);
    let over = 0, reclaimable = 0, protectedBytes = 0, unknown = 0, used = 0, totalReclaimable = 0, totalProtected = 0;
    for (const node of affected) {
      const ownPath = targets.get(node.node_uuid)?.cache_path;
      const nextPath = ownPath || values.cachePath;
      const changedPath = !nextPath || nextPath !== node.cache_path;
      if (!node.cache || node.state === "offline" || changedPath) { unknown++; continue; }
      used += node.cache.used_bytes;
      totalReclaimable += node.cache.reclaimable_bytes;
      totalProtected += node.cache.protected_bytes;
      if (defaultBytes > 0 && node.cache.used_bytes > defaultBytes) {
        over++;
        reclaimable += node.cache.reclaimable_bytes;
        protectedBytes += node.cache.protected_bytes;
      }
    }
    return { count: affected.length, own: (preview.storage.nodes.all?.length ?? 0) - affected.length, over, unknown, known: affected.length - unknown, used: formatBytes(used), totalReclaimable: formatBytes(totalReclaimable), totalProtected: formatBytes(totalProtected), reclaimable: formatBytes(reclaimable), protected: formatBytes(protectedBytes) };
  }, [preview.storage, values.nodes, values.cachePath, values.cacheMaxGiB, baseline, defaultBytes]);
  const readOnlyResult = probeOK && probe.status === "done" && !probe.result.writable;
  const width = storageTypeInfo(values.type).cache ? 1080 : 720;

  return (
    <Dialog open={open} onOpenChange={(nextOpen) => { if (!nextOpen && !saving) onClose(); }}>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={saving} style={{ width: `min(${width}px, calc(100vw - 32px))` }} className="flex max-w-none flex-col gap-4">
        <DialogHeader className="shrink-0">
          <DialogTitle>{editing ? t("form.editTitle", { name: storage?.name }) : t("form.addTitle")}</DialogTitle>
        </DialogHeader>
        <div className="-mx-1 flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-1 pb-1">
          {wizard && (
            <WizardSteps current={step} titles={wizardSteps.map(key => t(`cacheDraft.step.${key}`))} />
          )}
          <form className="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); void save(); }}>
            {(!wizard || step === 0) && (
              <>
                <div className="flex flex-col gap-1.5">
                  <span className="text-body font-medium text-fg-default">{t("form.type")}</span>
                  {editing ? (
                    <div><Badge size="sm">{storageTypeLabel(t, values.type)}</Badge></div>
                  ) : (
                    <RadioGroup
                      aria-label={t("form.type")}
                      value={values.type}
                      onValueChange={(nextType) => { patch({ type: nextType as StorageType }); setProbe({ status: "idle" }); }}
                      className="flex w-auto flex-row flex-wrap gap-1"
                    >
                      {STORAGE_TYPES.map((type, index) => (
                        <RadioItem key={type} index={index} value={type} label={storageTypeLabel(t, type)} />
                      ))}
                    </RadioGroup>
                  )}
                  <p className="m-0 text-label text-fg-muted">{t(`form.typeHelp.${values.type}`)}</p>
                </div>
                <div className="flex flex-col gap-1.5">
                  <label htmlFor="storage-name" className="text-body font-medium text-fg-default">{t("form.name")}</label>
                  <Input id="storage-name" value={values.name} aria-invalid={showError("name") ? true : undefined} onChange={(e) => patch({ name: e.target.value })} />
                  <span className={showError("name") ? "text-label text-fg-danger" : "text-label text-fg-muted"} role={showError("name") ? "alert" : undefined}>{showError("name") ?? t("form.nameHelp")}</span>
                </div>
                {storageTypeInfo(values.type).nfs && (
                  <div className="flex flex-col gap-1.5">
                    <label htmlFor="storage-export" className="text-body font-medium text-fg-default">{t("form.export")}</label>
                    <Input id="storage-export" value={values.export} disabled={editing} aria-invalid={showError("export") ? true : undefined} placeholder="nfs.example.internal:/export/models" onChange={(e) => patch({ export: e.target.value })} />
                    <span className={showError("export") ? "text-label text-fg-danger" : "text-label text-fg-muted"} role={showError("export") ? "alert" : undefined}>{showError("export") ?? (editing ? t("form.exportLocked") : t("form.exportHelp"))}</span>
                  </div>
                )}
                <div className="flex flex-col gap-1.5">
                  <label htmlFor="storage-path" className="text-body font-medium text-fg-default">{t(values.type === "local" ? "form.path" : values.type === "shared_dir" ? "form.sharedPath" : "form.mountPoint")}</label>
                  <Input id="storage-path" value={values.path} aria-invalid={showError("path") ? true : undefined} placeholder={storageTypeInfo(values.type).nfs ? named(defaults?.mount_root) : values.type === "local" ? defaults?.local_path ?? "" : "/mnt/shared/models"} onChange={(e) => patch({ path: e.target.value })} />
                  <span className={showError("path") ? "text-label text-fg-danger" : "text-label text-fg-muted"} role={showError("path") ? "alert" : undefined}>{showError("path") ?? t(values.type === "local" ? "form.pathHelp" : values.type === "shared_dir" ? "form.sharedPathHelp" : "form.mountPointHelp", { mount: named(defaults?.mount_root) })}</span>
                </div>
                {storageTypeInfo(values.type).nfs && (
                  <div className="flex flex-col gap-1.5">
                    <label htmlFor="storage-options" className="text-body font-medium text-fg-default">{t("form.mountOptions")}</label>
                    <Input id="storage-options" value={values.mountOptions} placeholder="vers=4.2,nconnect=4" onChange={(e) => patch({ mountOptions: e.target.value })} />
                    <span className="text-label text-fg-muted">{t("form.mountOptionsHelp")}</span>
                  </div>
                )}
              </>
            )}
            {storageTypeInfo(values.type).cache && (!wizard || step === 2) && (
              <>
                <div className="flex flex-col gap-1.5">
                  <label htmlFor="storage-cache-path" className="text-body font-medium text-fg-default">{t("form.cachePath")}</label>
                  <Input id="storage-cache-path" value={values.cachePath} aria-invalid={showError("cachePath") ? true : undefined} placeholder={defaults ? t("form.cachePathPlaceholder", { cache: named(defaults.cache_root) }) : ""} onChange={(e) => patch({ cachePath: e.target.value })} />
                  <span className={showError("cachePath") ? "text-label text-fg-danger" : "text-label text-fg-muted"} role={showError("cachePath") ? "alert" : undefined}>{showError("cachePath") ?? t("form.cachePathHelp")}</span>
                </div>
                <div className="flex flex-col gap-1.5">
                  <span className="text-body font-medium text-fg-default">{t("cacheDraft.defaultPolicy")}</span>
                  <StorageCachePolicyFields id="storage-cache-max" label={t("form.cacheMax")} value={defaultBytes} onChange={(value) => patch({ cacheMaxGiB: (value ?? 0) / 1024 ** 3 })} />
                  <span className={showError("cacheMax") ? "text-label text-fg-danger" : "text-label text-fg-muted"} role={showError("cacheMax") ? "alert" : undefined}>{showError("cacheMax") ?? t("cacheDraft.defaultHelp")}</span>
                </div>
                {preview.loading && <Notice tone="info" title={t("cacheDraft.previewLoading")} />}
                {preview.error && (
                  <Notice
                    tone="warning"
                    title={t("cacheDraft.previewFailed")}
                    action={<Button type="button" variant="secondary" size="sm" onClick={preview.retry}>{t("detail.retry")}</Button>}
                  >
                    {storageErrorText(t, preview.error)}
                  </Notice>
                )}
                {defaultImpact && (
                  <Notice tone={defaultImpact.over ? "warning" : "info"} title={t("cacheDraft.defaultImpact", defaultImpact)}>
                    <div className="flex flex-col gap-1">
                      {defaultImpact.known > 0 && <span>{t("cacheDraft.currentUsage", { ...defaultImpact, reclaimable: defaultImpact.totalReclaimable, protected: defaultImpact.totalProtected })}</span>}
                      <span>{t("cacheDraft.trimImpact", defaultImpact)}</span>
                      <span>{t("cacheDraft.unknownImpact", defaultImpact)}</span>
                    </div>
                  </Notice>
                )}
                {editing && values.cachePath !== baseline.cachePath && <Notice tone="info" title={t("cacheDraft.pathNotice")} />}
                <StorageCacheDraftTable values={values} nodes={nodes} storage={preview.storage ?? storage ?? undefined} onChange={patch} />
                {showError("overrides") && <Notice tone="danger" title={showError("overrides")} />}
              </>
            )}
            {(!wizard || step === 1) && (
              <div className="flex flex-col gap-1.5">
                <span className="text-body font-medium text-fg-default">{t("form.scope.title")}</span>
                <StorageTargetsEditor values={values} nodes={nodes} errors={touched ? errors : {}} onChange={patch} />
              </div>
            )}
            {wizard && step === 3 && (
              <Facts
                columns={1}
                items={[
                  { key: "name", label: t("form.name"), value: values.name },
                  { key: "export", label: t("form.export"), value: values.export },
                  { key: "scope", label: t("form.scope.title"), value: t(`form.scope.${values.scope}`) },
                  { key: "path", label: t("form.cachePath"), value: values.cachePath || named(defaults?.cache_root) },
                  { key: "limit", label: t("cacheDraft.defaultPolicy"), value: defaultBytes === 0 ? t("cachePolicy.unlimited") : formatBytes(defaultBytes) },
                  { key: "own", label: t("cacheDraft.exceptions"), value: values.nodes.filter((node) => node.cache_path || node.cache_max_bytes != null).length },
                ]}
              />
            )}
          </form>
          <div className="flex w-full flex-col gap-2">
            {probe.status === "running" && <Notice tone="info" title={t("probe.running")} />}
            {probe.status === "error" && <Notice tone="danger" title={t("probe.requestFailed")}>{probe.message}</Notice>}
            {probe.status === "done" && <StorageProbePanel result={probe.result} />}
            {probe.status === "done" && !probeCurrent && <Notice tone="warning" title={t("probe.stale")} />}
            {mustProbe && probe.status === "idle" && <span className="text-label text-fg-muted">{t("probe.required")}</span>}
            {submitError && <Notice tone="danger" title={t("form.saveFailed")}>{submitError}</Notice>}
          </div>
        </div>
        <DialogFooter className="shrink-0">
          <Button type="button" variant="ghost" disabled={saving} onClick={onClose}>{t("form.cancel")}</Button>
          {wizard && step > 0 && <Button type="button" variant="secondary" disabled={saving} onClick={() => setStep((current) => current - 1)}>{t("cacheDraft.back")}</Button>}
          {network && (!wizard || step === 3) && <Button type="button" variant="secondary" loading={probe.status === "running"} disabled={saving} onClick={() => void runProbe()}>{t("form.probe")}</Button>}
          {wizard && step < 3
            ? <Button type="button" variant="primary" onClick={next}>{t("cacheDraft.next")}</Button>
            : <Button type="button" variant="primary" loading={saving} disabled={!canSave} onClick={() => void save()}>{t(readOnlyResult ? "form.saveReadOnly" : "form.save")}</Button>}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
