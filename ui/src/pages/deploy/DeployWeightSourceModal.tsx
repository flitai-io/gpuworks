import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogFooter } from "../../components/ui/dialog";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { RadioGroupItem, RadioGroup } from "../../components/ui/radio-group";
import { useTranslation } from "react-i18next";
import type { WeightSource } from "../../api";
import { productMessageText } from "../../apiError";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { ModelSourceTag } from "../ModelsPageParts";
import type { TemplateSpecSelection } from "./deployHelpers";
import type { SourceTest, WeightModel } from "./useTemplateWeightSource";
import ModelRegistrationDetails from "./ModelRegistrationDetails";

export default function DeployWeightSourceModal({
  open,
  loading,
  selection,
  choice,
  matches = [],
  useModel,
  onUseModel,
  onChoice,
  sourceTest,
  onRetest,
  onCancel,
  onConfirm,
  mayRegister = true,
}: {
  open: boolean;
  loading: boolean;
  selection?: TemplateSpecSelection;
  choice?: WeightSource;
  /** Registered models whose repo id the template declares; asked to confirm when any. */
  matches?: WeightModel[];
  useModel?: number | "template";
  onUseModel?: (value: number | "template") => void;
  onChoice: (value: WeightSource) => void;
  /** The server's test of the chosen source; registering waits for it to say proceed. */
  sourceTest?: SourceTest;
  onRetest: () => void;
  onCancel: () => void;
  onConfirm: () => void;
  /** Whether the viewer may register a model from a declared source (models.create). */
  mayRegister?: boolean;
}) {
  const { t, i18n } = useTranslation("deploy");
  const sources = selection?.spec.weight_sources || [];
  const remoteSources = sources.filter((source) => ["huggingface", "modelscope"].includes(source.provider.toLowerCase()));
  const localOnly = sources.length > 0 && remoteSources.length === 0 && sources.some((source) => source.provider.toLowerCase() === "local");
  const hasMatches = matches.length > 0;
  const choosingSource = !hasMatches || useModel === "template";
  const choosingSourceOnly = useModel === "template";
  const usingModel = typeof useModel === "number";
  const ready = (usingModel && matches.some((model) => model.id === useModel)) ||
    (choosingSource && !!choice && !!sourceTest && !sourceTest.testing && !!sourceTest.answer?.proceed);
  const answer = sourceTest && !sourceTest.testing ? sourceTest.answer : undefined;
  const retest = <Button variant="secondary" size="sm" onClick={onRetest}>{t("sourceTest.again")}</Button>;
  const testResult = !choice || !sourceTest ? null
    : sourceTest.testing ? <Notice title={t("sourceTest.testing")} />
    : answer?.proceed ? <Notice title={answer.present ? t("sourceTest.present") : t("sourceTest.served", { host: answer.host })} />
    : <Notice
      tone="danger"
      action={retest}
      title={answer?.reason ? productMessageText((key, options) => i18n.t(key, { ns: "common", ...options }), answer.reason) : t("sourceTest.failed", { detail: sourceTest.error })}
    />;
  const sourceSelect = (<>
    <OptionSelect
      value={choice ? JSON.stringify(choice) : undefined}
      onChange={(value) => onChoice(JSON.parse(value) as WeightSource)}
      style={{ width: "100%" }}
      placeholder={t("action.selectSourcePlaceholder")}
      aria-label={t("action.selectSourcePlaceholder")}
      options={remoteSources.map((source) => ({
        value: JSON.stringify(source),
        label: `${source.provider === "modelscope" ? t("action.modelScope") : t("action.huggingFace")} · ${source.repo_id}`,
      }))}
    />
    {testResult && <div style={{ marginTop: 12 }}>{testResult}</div>}
  </>);
  return (
    <Dialog open={open} onOpenChange={next => { if (!next && !loading) onCancel(); }} disablePointerDismissal={loading}>
      <DialogContent nestedBackdrop className="flex flex-col"
        closeButtonLabel={t("common:actions.close")}
        closeButtonDisabled={loading}
        style={{ width: "min(520px, calc(100vw - 2rem))", maxWidth: "calc(100vw - 2rem)" }}
      >
        <DialogHeader><DialogTitle>{hasMatches ? t("weightSourceModal.confirmTitle") : t("action.selectWeightSource")}</DialogTitle></DialogHeader>
        <div data-slot="dialog-body" className="relative min-h-0 flex-1 overflow-y-auto">
          <div className="grid grid-cols-1 gap-4">
      {hasMatches ? (
        <>
          <p>{t(localOnly ? "weightSourceModal.localDescription" : "weightSourceModal.confirmDescription")}</p>
          <RadioGroup
            className="grid-cols-1"
            value={useModel == null ? "" : String(useModel)}
            style={{ width: "100%" }}
            onValueChange={(event) => onUseModel?.(event === "template" ? event : Number(event))}
          >
            <div style={{ width: "100%" }} className="inline-flex flex-col gap-2">
              {matches.map((model) => (
                <label key={model.id} className="inline-flex items-center gap-2"><RadioGroupItem value={String(model.id)} />
                  <span className="inline-flex min-w-0 flex-wrap items-center gap-2 wrap-anywhere">
                    <strong>{model.name || model.source_id}</strong>
                    <ModelSourceTag source={model.source} />
                    <span className="text-fg-muted">{model.source_id}</span>
                    <ModelRegistrationDetails model={model} />
                  </span>
                </label>
              ))}
              {mayRegister && remoteSources.length > 0 && <label className="inline-flex items-center gap-2"><RadioGroupItem value="template" />{t("weightSourceModal.registerFromTemplate")}</label>}
            </div>
          </RadioGroup>
          {useModel === "template" && <div style={{ marginTop: 12 }}>{sourceSelect}</div>}
        </>
      ) : (
        <>
          <p>{t(localOnly ? "weightSourceModal.localMissing" : "action.selectWeightSourceDescription")}</p>
          {!localOnly && sourceSelect}
        </>
      )}
          </div>
        </div>
        <DialogFooter>
          <Button variant="tertiary" disabled={loading} onClick={onCancel}>{t("shared.cancel")}</Button>
          <Button variant="primary" loading={loading} disabled={!ready} onClick={onConfirm}>{localOnly || (hasMatches && !choosingSourceOnly) ? t("weightSourceModal.useModel") : t("action.registerAndDeploy")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
