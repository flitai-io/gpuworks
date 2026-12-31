import { message } from "../../ui-kit/feedback";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import { Input } from "../../components/ui/input";
import { Button } from "../../components/ui/button";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type Branding, type BrandingOptions } from "../../api";
import { APIError, apiErrorText } from "../../apiError";
import { useIsAdmin } from "../../components/useIsAdmin";
import { previewLogos, DEFAULT_PRODUCT_NAME, setBranding } from "../../branding";
import { previewColorMode, useIsPreviewingColorMode } from "../../theme/colorMode";
import { previewThemeColor } from "../../theme/themeColor";
import BrandingLogoField from "./BrandingLogoField";
import ThemeColorField from "./ThemeColorField";
import SettingsSection from "./SettingsSection";


/** BRANDING_ANCHOR is the fragment links to this card use (/settings#branding). */
export const BRANDING_ANCHOR = "branding";

// The server's limits; the inputs stop at them so a save cannot fail on length.
const PRODUCT_NAME_MAX = 32;
const CONSOLE_TITLE_MAX = 64;
const LOGIN_DESCRIPTION_MAX = 200;

export default function BrandingCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const [draft, setDraft] = useState<Branding>();
  const [options, setOptions] = useState<BrandingOptions>();
  const [saved, setSaved] = useState<Branding>();
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    let active = true;
    Promise.all([api.branding(), api.brandingOptions()]).then(([value, choices]) => {
      if (!active) return;
      setOptions(choices);
      setSaved(value);
      setDraft(value);
      setLoadError("");
      setBranding(value);
    }).catch((error) => { if (active) setLoadError(apiErrorText(tCommon, error)); });
    return () => { active = false; };
  }, [attempt]);

  const previewingMode = useIsPreviewingColorMode();
  const modeChanged = draft?.theme_mode !== saved?.theme_mode;
  const logoChanged = draft?.logo !== saved?.logo || draft?.logo_dark !== saved?.logo_dark;
  const colorChanged = draft?.theme_color !== saved?.theme_color;
  // Editing the colour must not reassert a mode the top bar has overridden.
  useLayoutEffect(() => {
    if (!modeChanged) return;
    previewColorMode(draft?.theme_mode || "light");
    return () => previewColorMode();
  }, [modeChanged, draft?.theme_mode]);
  useLayoutEffect(() => {
    if (!colorChanged) return;
    previewThemeColor(draft?.theme_color ?? "");
    return () => previewThemeColor();
  }, [colorChanged, draft?.theme_color]);

  useLayoutEffect(() => {
    if (!logoChanged) return;
    previewLogos(draft?.logo, draft?.logo_dark);
    return () => previewLogos();
  }, [logoChanged, draft?.logo, draft?.logo_dark]);

  const edit = (patch: Partial<Branding>) => setDraft((current) => current && { ...current, ...patch });
  const product = useRef<HTMLInputElement>(null);
  const title = useRef<HTMLInputElement>(null);
  const disabled = !isAdmin || !draft || saving;

  const save = async () => {
    if (!draft || !saved || saving) return;
    setSaving(true);
    try {
      // Leave fields edited in another session alone, including either logo.
      // The server drops the dark logo when a new light one arrives alone, so name it even if it is the same file again.
      const changes = Object.entries(draft).filter(([key, value]) =>
        saved[key as keyof Branding] !== value || (key === "logo_dark" && value !== "" && draft.logo !== saved.logo));
      const result = await api.updateBranding(Object.fromEntries(changes));
      setSaved(result);
      setDraft(result);
      setBranding(result, modeChanged);
      message.success(t("branding.saved"));
    } catch (error) {
      const detail = apiErrorText(tCommon, error);
      const field = error instanceof APIError && error.code.startsWith("BRANDING_SVG_") ? error.params?.field : undefined;
      message.error(t("error.save", { detail: field === "logo" || field === "logo_dark" ? t(`branding.logoRefused.${field}`, { detail }) : detail }));
    } finally {
      setSaving(false);
    }
  };

  return (
    <SettingsSection
      id={BRANDING_ANCHOR}
      title={t("branding.title")}
      extra={<Button loading={saving} disabled={disabled} onClick={() => void save()}>{t("common.save")}</Button>}
    >
      <div className="flex flex-col w-full gap-2 settings-fields">
        {loadError && <Notice tone="danger" title={loadError} action={<Button variant="secondary" size="sm" onClick={() => setAttempt((n) => n + 1)}>{tCommon("actions.retry")}</Button>} />}
        {!isAdmin && <Notice tone="info" title={t("branding.adminOnly")} />}
        <div className="mt-2 flex flex-col gap-5">
          <BrandingLogoField logo={draft?.logo ?? ""} darkLogo={draft?.logo_dark ?? ""}
            disabled={disabled} onChange={edit} />
          {draft && options && <ThemeColorField
            value={draft.theme_color} colors={options.theme_colors} onChange={(theme_color) => edit({ theme_color })}
            mode={draft.theme_mode} modes={options.theme_modes} onModeChange={(theme_mode) => edit({ theme_mode })}
            disabled={disabled} previewing={previewingMode || colorChanged}
          />}
          <div className="flex flex-col gap-1.5">
            <label className="text-body" htmlFor="branding-consoleTitle">{t("branding.consoleTitle")}</label>
            <div className="flex items-center gap-1">
              <Input ref={title} id="branding-consoleTitle" disabled={disabled}
                value={draft?.console_title ?? ""}
                placeholder={t("branding.consoleTitlePlaceholder")}
                maxLength={CONSOLE_TITLE_MAX}
                onChange={(event) => edit({ console_title: event.target.value })}
              />

              {draft?.console_title && <Button variant="ghost" size="sm" disabled={disabled} aria-label={tCommon("picker.clear")}
                iconOnly onClick={() => { edit({ console_title: "" }); title.current?.focus(); }}><ConsoleIcon.close /></Button>}
              <span className="whitespace-nowrap text-label text-fg-muted">{draft?.console_title?.length ?? 0} / {CONSOLE_TITLE_MAX}</span>
            </div>
          </div>
          <div className="flex flex-col gap-1.5">
            <div className="flex items-center gap-1">
              <label className="text-body" htmlFor="branding-productName">{t("branding.productName")}</label>
              <HelpTip content={t("branding.productNameHelp")} />
            </div>
            <div className="flex items-center gap-1">
              <Input ref={product} id="branding-productName" disabled={disabled}
                value={draft?.product_name ?? ""}
                placeholder={DEFAULT_PRODUCT_NAME}
                maxLength={PRODUCT_NAME_MAX}
                onChange={(event) => edit({ product_name: event.target.value })}
              />

              {draft?.product_name && <Button variant="ghost" size="sm" disabled={disabled} aria-label={tCommon("picker.clear")}
                iconOnly onClick={() => { edit({ product_name: "" }); product.current?.focus(); }}><ConsoleIcon.close /></Button>}
              <span className="whitespace-nowrap text-label text-fg-muted">{draft?.product_name?.length ?? 0} / {PRODUCT_NAME_MAX}</span>
            </div>
          </div>
          <div className="flex flex-col gap-1.5">
            <label className="text-body" htmlFor="branding-loginDescription">{t("branding.loginDescription")}</label>
            <AutoTextarea id="branding-loginDescription" disabled={disabled}
              value={draft?.login_description ?? ""}
              placeholder={tCommon("branding.defaultLoginDescription")}
              maxLength={LOGIN_DESCRIPTION_MAX}
              counted
              minRows={2} maxRows={5}
              onChange={(event) => edit({ login_description: event.target.value })}
            />
            <span className="text-label text-fg-muted">{t("branding.loginDescriptionHelp")}</span>
          </div>
        </div>
      </div>
    </SettingsSection>
  );
}
