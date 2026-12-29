import { HelpTip } from "../../ui-kit/HelpTip";
import { message } from "../../ui-kit/feedback";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { Notice } from "../../ui-kit/Notice";
import { Input } from "../../components/ui/input";
import { Button } from "../../components/ui/button";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type Branding } from "../../api";
import { apiErrorText } from "../../apiError";
import { useIsAdmin } from "../../components/useIsAdmin";
import { BrandMark, DEFAULT_PRODUCT_NAME, setBranding } from "../../branding";
import LogoCropModal from "./LogoCropModal";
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
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);
  // The picked image waiting in the crop dialog.
  const [picked, setPicked] = useState<File | null>(null);

  const load = () => api.branding()
    .then((value) => { setDraft(value); setLoadError(""); })
    .catch((error) => setLoadError(apiErrorText(tCommon, error)));
  useEffect(() => { void load(); }, []);

  const edit = (patch: Partial<Branding>) => setDraft((current) => current && { ...current, ...patch });
  const product = useRef<HTMLInputElement>(null);
  const title = useRef<HTMLInputElement>(null);
  const picker = useRef<HTMLInputElement>(null);
  const disabled = !isAdmin || !draft;

  const pickLogo = (file: File) => {
    if (file.type.startsWith("image/")) setPicked(file);
    else message.error(t("branding.logoError.notImage"));
  };

  const save = async () => {
    if (!draft) return;
    setSaving(true);
    try {
      const saved = await api.updateBranding(draft);
      setDraft(saved);
      setBranding(saved);
      message.success(t("branding.saved"));
    } catch (error) {
      message.error(t("error.save", { detail: apiErrorText(tCommon, error) }));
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
        {loadError && <Notice tone="danger" title={loadError} action={<Button variant="secondary" size="sm" onClick={() => void load()}>{tCommon("actions.retry")}</Button>} />}
        {!isAdmin && <Notice tone="info" title={t("branding.adminOnly")} />}
        <div className="mt-2 flex flex-col gap-5">
          <div className="flex flex-col gap-1.5">
            <label className="text-body" htmlFor="branding-logo">{t("branding.logo")}</label>
            <div className="flex items-center flex-wrap gap-3">
              <span className="branding-logo-preview"><BrandMark logo={draft?.logo ?? ""} /></span>
              <input hidden id="branding-logo" ref={picker} type="file" disabled={disabled} accept="image/png,image/jpeg,image/webp,image/svg+xml"
                onChange={(event) => {
                  const file = event.target.files?.[0];
                  event.target.value = "";
                  if (file) pickLogo(file);
                }} />
              <Button variant="secondary" leadingIcon={ConsoleIcon.upload} disabled={disabled}
                onDragOver={(event) => event.preventDefault()}
                onDrop={(event) => {
                  event.preventDefault();
                  const file = event.dataTransfer.files[0];
                  if (!disabled && file) pickLogo(file);
                }}
                onClick={() => picker.current?.click()}>{t("branding.uploadLogo")}</Button>
              {draft?.logo && <Button variant="secondary" disabled={disabled} onClick={() => edit({ logo: "" })}>{t("branding.restoreDefault")}</Button>}
            </div>
            <span className="text-label text-fg-muted">{t("branding.logoHint")} <HelpTip content={t("branding.logoHelp")} /></span>
          </div>
          <div className="flex flex-col gap-1.5">
            <label className="text-body" htmlFor="branding-productName">{t("branding.productName")}</label>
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
            <span className="text-label text-fg-muted">{t("branding.productNameHint")}</span>
          </div>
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
            <span className="text-label text-fg-muted">{t("branding.consoleTitleHint")}</span>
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
      <LogoCropModal
        file={picked}
        onCancel={() => setPicked(null)}
        onConfirm={(logo) => { edit({ logo }); setPicked(null); }}
      />
    </SettingsSection>
  );
}
