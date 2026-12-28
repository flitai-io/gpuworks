import Download04Icon from "@hugeicons/core-free-icons/Download04Icon";
import FloppyDiskIcon from "@hugeicons/core-free-icons/FloppyDiskIcon";
import { Component, Suspense, lazy, useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import { api, type CatalogTemplateExport, type ProductWarning } from "../api";
import { saveBlob } from "../apiFiles";
import { APIError, apiErrorText, productMessageText } from "../apiError";
import { CheckStatusBadge } from "../checkStatus";
import { useCopy } from "../components/CopyButton";
import { useIsAdmin } from "../components/useIsAdmin";
import { Button } from "../components/ui/button";
import { Checkbox } from "../components/ui/checkbox";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../components/ui/dialog";
import { Textarea } from "../components/ui/textarea";
import { createHugeIcon } from "../lib/huge-icon";
import { AutoTextarea } from "../ui-kit/AutoTextarea";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { message } from "../ui-kit/feedback";
import { Notice } from "../ui-kit/Notice";
import { Spinner } from "../ui-kit/Spinner";
import { yamlModelID } from "./inferenceTemplateFlat";

const DownloadIcon = createHugeIcon(Download04Icon);
const SaveIcon = createHugeIcon(FloppyDiskIcon);

// CodeMirror needs requestAnimationFrame; environments without it (test
// runners, restricted embedders) edit the YAML in a plain textarea.
const codeMirrorSupported = typeof window !== "undefined" && typeof window.requestAnimationFrame === "function";
const LazyYamlEditor = lazy(() => import("./yamlEditor"));

class EditorBoundary extends Component<{ children: ReactNode; fallback: ReactNode }, { failed: boolean }> {
  state = { failed: false };
  static getDerivedStateFromError() { return { failed: true }; }
  render() { return this.state.failed ? this.props.fallback : this.props.children; }
}

const TEMPLATE_EXPORT_UNAVAILABLE = "TEMPLATE_EXPORT_UNAVAILABLE";

// DeploymentCatalogTemplateModal saves a running deployment as an inference
// template. The server tests the deployment's operations and writes the YAML
// from what the deployment ran; this dialog shows what was tested and what is
// missing, lets the user keep env vars the server left out, edit the YAML, and
// download it with its test record or save it into the catalog (an
// administrator's action, the same import the template editor uses).
export default function DeploymentCatalogTemplateModal({ deploymentID, onClose }: { deploymentID: number; onClose: () => void }) {
  const { t } = useTranslation("deployments");
  const { t: tCommon } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const [copy, copyHolder] = useCopy();
  const [exported, setExported] = useState<CatalogTemplateExport>();
  const [yaml, setYAML] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [keepEnv, setKeepEnv] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState("");
  const [imported, setImported] = useState<{ yaml: string; archive?: string; model?: string }>();
  const saved = imported?.yaml === yaml && imported.archive === exported?.package_base64;
  const generation = useRef(0);
  const controller = useRef<AbortController>(undefined);
  const savingRef = useRef(false);

  const exportErrorText = useCallback((reason: unknown): string => {
    if (reason instanceof APIError && reason.code === TEMPLATE_EXPORT_UNAVAILABLE) {
      const why = String(reason.params?.topology_issue ?? reason.params?.reason ?? "");
      return t(`catalogTemplate.reason.${why}`, { defaultValue: apiErrorText(tCommon, reason) });
    }
    return apiErrorText(tCommon, reason);
  }, [t, tCommon]);
  const errorText = useRef(exportErrorText);
  errorText.current = exportErrorText;

  const run = useCallback(async (includeEnv: string[]) => {
    // Rebuilding supersedes only the export. An import belongs to the open deployment.
    controller.current?.abort();
    const request = new AbortController();
    controller.current = request;
    setLoading(true);
    setExported(undefined);
    setYAML("");
    setImported(undefined);
    setError("");
    setSaveError("");
    try {
      const answer = await api.exportCatalogTemplate(deploymentID, [...includeEnv].sort(), request.signal);
      if (request.signal.aborted) return;
      setExported(answer);
      setYAML(answer.yaml);
    } catch (reason) {
      if (request.signal.aborted) return;
      setExported(undefined);
      setError(errorText.current(reason));
    } finally {
      if (!request.signal.aborted) setLoading(false);
    }
  }, [deploymentID]);

  useEffect(() => {
    savingRef.current = false;
    setSaving(false);
    setKeepEnv([]);
    void run([]);
    return () => { generation.current++; controller.current?.abort(); };
  }, [run]);

  const download = () => {
    if (!exported) return;
    const file = templateFile(exported, yaml);
    saveBlob(file, file.name);
  };

  const save = async () => {
    if (!exported || savingRef.current) return;
    const current = generation.current;
    const submittedYAML = yaml;
    savingRef.current = true;
    setSaving(true);
    setSaveError("");
    try {
      const file = templateFile(exported, submittedYAML);
      const result = exported.managed
        ? await api.saveDeploymentCopy(deploymentID, file, exported.save_token ?? "")
        : await api.importInferenceTemplates(file, false);
      if (generation.current !== current) return;
      setImported({
        yaml: submittedYAML, archive: exported.package_base64,
        model: result?.model_id ?? (yamlModelID(submittedYAML) === exported.model_id ? exported.model_id : undefined),
      });
      message.success(t("catalogTemplate.saved"));
    } catch (reason) {
      if (generation.current !== current) return;
      setSaveError(apiErrorText(tCommon, reason));
    } finally {
      if (generation.current === current) {
        savingRef.current = false;
        setSaving(false);
      }
    }
  };

  const editor = (
    <EditorBoundary fallback={<YamlTextArea value={yaml} onChange={setYAML} ariaLabel={t("catalogTemplate.yaml")} />}>
      <Suspense fallback={<YamlTextArea value={yaml} onChange={setYAML} ariaLabel={t("catalogTemplate.yaml")} />}>
        {codeMirrorSupported
          ? <LazyYamlEditor value={yaml} onChange={setYAML} ariaLabel={t("catalogTemplate.yaml")} />
          : <YamlTextArea value={yaml} onChange={setYAML} ariaLabel={t("catalogTemplate.yaml")} />}
      </Suspense>
    </EditorBoundary>
  );

  return (
    <Dialog
      open
      disablePointerDismissal={saving}
      onOpenChange={(open, details) => {
        if (open) return;
        if (saving) details.cancel();
        else onClose();
      }}
    >
      <DialogContent nestedBackdrop
        className="flex flex-col"
        style={{ width: "min(920px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }}
        closeButtonLabel={tCommon("actions.close")}
        closeButtonDisabled={saving}
      >
        <DialogHeader className="shrink-0">
          <DialogTitle>{t("catalogTemplate.title")}</DialogTitle>
        </DialogHeader>
        {copyHolder}
        <div className="min-h-0 flex-1 overflow-y-auto">
          {loading && <div className="flex items-center justify-center py-8"><Spinner label={t("catalogTemplate.testing")} /></div>}
          {!loading && error && (
            <Notice
              tone="danger"
              title={t("catalogTemplate.failed")}
              action={<Button type="button" variant="secondary" size="sm" onClick={() => void run(keepEnv)}>{t("catalogTemplate.retry")}</Button>}
            >
              {error}
            </Notice>
          )}
          {!loading && exported && (
            <div className="space-y-3">
              {exported.verified
                ? <Notice tone="success" title={t("catalogTemplate.verified", { model: exported.model_id, spec: exported.spec_name })} />
                : <Notice tone="warning" title={t("catalogTemplate.notVerified")} />}
              <section aria-label={t("catalogTemplate.checks")} className="space-y-1.5">
                <div className="text-body font-semibold text-fg-default">{t("catalogTemplate.checks")}</div>
                <ul className="space-y-1.5 text-body text-fg-default">
                  {exported.checks.length === 0 && <li>{t("catalogTemplate.noOperations")}</li>}
                  {exported.checks.map((check) => (
                    <li key={check.operation} className="flex flex-wrap items-center gap-1.5">
                      <CheckStatusBadge status={check.status} />
                      <span>{productMessageText(tCommon, check)}</span>
                      {check.evidence && <code className="rounded-sm bg-emphasis px-1.5 py-0.5 font-mono text-label text-fg-default">{check.evidence}</code>}
                    </li>
                  ))}
                </ul>
              </section>
              <section aria-label={t("catalogTemplate.notes")} className="space-y-1.5">
                <div className="text-body font-semibold text-fg-default">{t("catalogTemplate.notes")}</div>
                <ul className="list-disc space-y-1 pl-5 text-body text-fg-default">
                  {exported.notes.filter((note) => !note.code.startsWith("operation_")).map((note, index) => (
                    <li key={`${note.code}-${index}`}>{noteText(t, note)}</li>
                  ))}
                </ul>
              </section>
              {(exported.excluded_env.length > 0 || keepEnv.length > 0) && (
                <section aria-label={t("catalogTemplate.env")} className="space-y-1.5">
                  <div className="text-body font-semibold text-fg-default">{t("catalogTemplate.env")}</div>
                  <p className="text-body text-fg-muted">{t("catalogTemplate.envHint")}</p>
                  <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
                    {[...new Set([...keepEnv, ...exported.excluded_env])].sort().map((key) => (
                      <label key={key} className="inline-flex cursor-pointer items-center gap-1.5 text-body text-fg-default">
                        <Checkbox
                          aria-label={key}
                          checked={keepEnv.includes(key)}
                          onCheckedChange={(checked) =>
                            setKeepEnv((current) =>
                              checked === true
                                ? (current.includes(key) ? current : [...current, key])
                                : current.filter((item) => item !== key),
                            )
                          }
                        />
                        <code className="font-mono text-label">{key}</code>
                      </label>
                    ))}
                    <Button type="button" variant="secondary" size="sm" leadingIcon={ConsoleIcon.refresh} onClick={() => void run(keepEnv)}>
                      {t("catalogTemplate.rebuild")}
                    </Button>
                  </div>
                </section>
              )}
              {exported.managed || exported.package_base64 ? (
                <div className="space-y-1.5">
                  <p className="text-body text-fg-muted">{t(exported.managed ? "catalogTemplate.managed" : "catalogTemplate.packaged")}</p>
                  <Textarea aria-label={t("catalogTemplate.yaml")} value={yaml} readOnly rows={12} className="font-mono" />
                </div>
              ) : editor}
              {!isAdmin && <p className="text-body text-fg-muted">{t("catalogTemplate.saveNeedsAdmin")}</p>}
              {saved && (
                <Notice
                  tone="success"
                  title={
                    <Link
                      className="underline underline-offset-2"
                      to={imported.model ? `/inference-templates/${imported.model.split("/").map(encodeURIComponent).join("/")}` : "/inference-templates"}
                    >
                      {t("catalogTemplate.openTemplate")}
                    </Link>
                  }
                />
              )}
            </div>
          )}
          {saveError && <Notice tone="danger" title={t("catalogTemplate.saveFailed")}>{saveError}</Notice>}
        </div>
        <DialogFooter className="shrink-0 flex-wrap [&_button]:max-w-full [&_button]:h-auto [&_button]:min-h-control-md [&_button]:whitespace-normal">
          {!loading && exported ? (
            <>
              {!exported.managed && <Button type="button" variant="secondary" leadingIcon={DownloadIcon} onClick={download}>
                {t(exported.package_base64 ? "catalogTemplate.downloadPackage" : "catalogTemplate.download")}
              </Button>}
              <Button type="button" variant="secondary" leadingIcon={ConsoleIcon.copy} onClick={() => void copy(exported.evidence, { success: t("catalogTemplate.evidenceCopied") })}>
                {t("catalogTemplate.copyEvidence")}
              </Button>
              {isAdmin && (
                <Button type="button" variant="primary" leadingIcon={SaveIcon} loading={saving} disabled={!exported.saveable || saved || (exported.managed && !exported.save_token)} onClick={() => void save()}>
                  {t("catalogTemplate.save")}
                </Button>
              )}
            </>
          ) : (
            <Button type="button" variant="secondary" disabled={saving} onClick={onClose}>
              {t("catalogTemplate.close")}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// A packaged export is immutable. Saving and downloading must use identical
// bytes including the launch assets, never the read-only YAML preview.
function templateFile(exported: CatalogTemplateExport, yaml: string) {
  const name = `${exported.model_id.replace(/[^a-z0-9._-]+/gi, "_")}.${exported.spec_name}`;
  if (exported.package_base64) {
    const bytes = Uint8Array.from(atob(exported.package_base64), character => character.charCodeAt(0));
    return new File([bytes], `${name}.gpuworks-catalog.tar.gz`, { type: "application/gzip" });
  }
  return new File([yaml], `${name}.yaml`, { type: "application/yaml" });
}

// noteText renders a note the server sends by code, in the reader's language.
function noteText(t: (key: string, options?: Record<string, unknown>) => string, note: ProductWarning): string {
  const params = { ...note.params } as Record<string, unknown>;
  if (Array.isArray(params.keys)) params.keys = (params.keys as string[]).join(", ");
  return t(`catalogTemplate.note.${note.code}`, { ...params, defaultValue: note.code });
}

function YamlTextArea({ value, onChange, ariaLabel }: { value: string; onChange: (value: string) => void; ariaLabel: string }) {
  return <AutoTextarea aria-label={ariaLabel} value={value} onChange={(event) => onChange(event.target.value)} minRows={12} maxRows={28} spellCheck={false} className="font-mono" />;
}
