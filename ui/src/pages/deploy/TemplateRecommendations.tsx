import { Spinner } from "../../ui-kit/Spinner";
import { Result } from "../../ui-kit/Result";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { DoneIcon } from "../models/icons";
import { useEffect, useState } from "react";
import { api, type InferenceTemplateIndex } from "../../api";
import type {
  DetectedTemplateChip,
  InferenceProfileSummary,
  InferenceTemplateIndexItem,
  Model,
} from "../../api";
import { useTranslation } from "react-i18next";
import {
  chipDisplayLabel,
  predicateLabel,
  specDisplayName,
} from "../inferenceTemplateFlat";

import { matchingProfiles } from "./templateRecommendationProfiles";
export { matchingProfiles, matchingTemplates } from "./templateRecommendationProfiles";

function currentHardware(chips: DetectedTemplateChip[]) {
  const seen = new Set<string>();
  return (
    chips
      .filter((chip) => {
        const key = `${chip.vendor}\u0000${chip.name}\u0000${chip.cc || ""}\u0000${chip.arch_id || ""}`;
        if (seen.has(key)) return false;
        seen.add(key);
        return true;
      })
      .map(chipDisplayLabel)
      .join(" · ") || "No online GPU reported"
  );
}

function profileMeta(
  profile: InferenceProfileSummary,
  t: (key: string, options?: Record<string, unknown>) => string,
) {
  return (
    [
      profile.quantization,
      profile.weight_bytes
        ? `${(profile.weight_bytes / 1024 ** 3).toFixed(1)} GiB`
        : "",
    ]
      .filter(Boolean)
      .join(" · ") || t("templateRecommendations.defaults")
  );
}

export default function TemplateRecommendations({
  nodeUUID,
  model,
  scenario,
  targetVendor,
  selectedID,
  selectedSpecName,
  onSelect,
}: {
  nodeUUID?: string;
  model?: Model;
  scenario?: string;
  targetVendor?: string;
  selectedID?: number;
  selectedSpecName?: string;
  onSelect: (
    template: InferenceTemplateIndexItem,
    profile: InferenceProfileSummary,
  ) => void;
}) {
  const { t, i18n } = useTranslation("deploy");
  const scopeKey = `${targetVendor || ""}\u0000${nodeUUID || ""}`;
  const [support, setSupport] = useState<{ key: string; index?: InferenceTemplateIndex; error?: string }>();
  const hasModel = Boolean(model);
  useEffect(() => {
    if (!targetVendor || !hasModel) { setSupport(undefined); return; }
    let active = true;
    setSupport({ key: scopeKey });
    void api.inferenceTemplateIndex({ vendor: targetVendor, node_uuid: nodeUUID }).then(
      (index) => { if (active) setSupport({ key: scopeKey, index }); },
      (reason) => { if (active) setSupport({ key: scopeKey, error: (reason as Error).message }); },
    );
    return () => { active = false; };
  }, [targetVendor, nodeUUID, scopeKey, hasModel]);
  const currentSupport = support?.key === scopeKey ? support : undefined;
  const chips = currentSupport?.index?.hardware || [];
  const allProfiles = matchingProfiles(
    currentSupport?.index?.items || [],
    model,
    scenario,
    targetVendor,
  );
  const matches = allProfiles.filter((item) => item.compatible);
  if (!model)
    return (
      <span className="text-fg-muted">
        {t("templateRecommendations.selectModel")}
      </span>
    );
  if (!targetVendor)
    return (
      <span className="text-fg-muted">
        {t("templateRecommendations.selectVendor")}
      </span>
    );
  if (currentSupport?.error) return <span className="text-fg-danger">{t("templateRecommendations.loadFailed", { detail: currentSupport.error })}</span>;
  if (!currentSupport?.index) return <Spinner label={t("common:picker.loading")} />;
  const hidden = allProfiles.filter((item) => !item.compatible);
  const hardware = currentHardware(chips);
  if (!allProfiles.length)
    return (
      <Result title={t("templateRecommendations.empty")} />
    );
  return (
    <div>
      {!matches.length && (
        <span className="text-fg-muted">
          {t("templateRecommendations.empty")}
        </span>
      )}
      <div className="deploy-template-grid">
        {matches.map(({ template, profile }) => {
          const selected =
            template.id === selectedID && profile.name === selectedSpecName;
          return (
            <Button
              key={`${template.id}:${profile.name}`}
              className={`deploy-template-option${selected ? " is-selected" : ""}`}
              onClick={() => onSelect(template, profile)}
              variant="tertiary"
              aria-pressed={selected}
              contentClassName="w-full justify-start"
            >
              <div className="inline-flex flex-col items-start gap-[3px]">
                <span className="inline-flex items-center gap-2">
                  <strong>
                    {template.display_title || template.model_id}
                  </strong>
                  {selected && <DoneIcon className="size-4 text-fg-brand" aria-hidden />}
                </span>
                <span className="text-fg-muted">
                  {specDisplayName(profile, i18n.language)} · {profile.engine} ·{" "}
                  {profile.scenario || t("templateRecommendations.general")}
                </span>
                <span className="text-fg-muted">
                  {t("templateRecommendations.requires")}:{" "}
                  <code>
                    {predicateLabel(profile)}
                  </code>
                </span>
                <span className="text-fg-muted">
                  {profileMeta(profile, t)}
                </span>
                <Badge status="success" size="sm">
                  {t("templateRecommendations.deployable")}
                </Badge>
              </div>
            </Button>
          );
        })}
      </div>
      <span className="text-fg-muted deploy-template-hardware">
        {t("templateRecommendations.currentHardware")}: {hardware}
        <br />{t("templateRecommendations.compatibilityScope")}
      </span>
      {hidden.length > 0 && (
        <details className="deploy-template-unavailable">
          <summary>
            {t("templateRecommendations.otherProfiles", {
              count: hidden.length,
            })}
          </summary>
          {hidden.map(({ template, profile }) => (
            <p key={`${template.id}:${profile.name}`} className="text-fg-muted">
              <strong>{template.display_title || template.model_id}</strong> ·{" "}
              {specDisplayName(profile, i18n.language)} · {profile.engine} ·{" "}
              {profileMeta(profile, t)}
              <br />
              {t("templateRecommendations.requires")}:{" "}
              <code>
                {predicateLabel(profile)}
              </code>
              <br />
              {t("templateRecommendations.currentHardware")}: {hardware} ·{" "}
              {t("templateRecommendations.chipUnavailable")}
            </p>
          ))}
        </details>
      )}
    </div>
  );
}
