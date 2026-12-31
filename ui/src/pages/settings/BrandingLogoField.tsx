import { useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Branding } from "../../api";
import { BrandMark } from "../../branding";
import { Button } from "../../components/ui/button";
import type { ColorMode } from "../../theme/colorMode";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { message } from "../../ui-kit/feedback";
import { HelpTip } from "../../ui-kit/HelpTip";
import LogoCropModal, { logoSurface } from "./LogoCropModal";

interface Props {
  logo: string;
  darkLogo: string;
  disabled: boolean;
  onChange: (logos: Pick<Branding, "logo" | "logo_dark">) => void;
}

export default function BrandingLogoField({ logo, darkLogo, disabled, onChange }: Props) {
  const { t } = useTranslation("settings");
  const picker = useRef<HTMLInputElement>(null);
  const target = useRef<ColorMode>("light");
  const [picked, setPicked] = useState<File>();
  // Kept after the dialog closes, so its surface does not change while it fades out.
  const [pickedMode, setPickedMode] = useState<ColorMode>("light");

  function pick(file: File | undefined, mode: ColorMode) {
    if (disabled || !file) return;
    if (file.type.startsWith("image/")) {
      setPicked(file);
      setPickedMode(mode);
    } else message.error(t("branding.logoError.notImage"));
  }

  function upload(mode: ColorMode, label: string, accessibleName?: string) {
    return <Button variant="secondary" size={logo ? "sm" : "md"} leadingIcon={logo ? undefined : ConsoleIcon.upload}
      aria-label={accessibleName} disabled={disabled} onDragOver={(event) => event.preventDefault()}
      onDrop={(event) => {
        event.preventDefault();
        pick(event.dataTransfer.files[0], mode);
      }}
      onClick={() => {
        target.current = mode;
        picker.current?.click();
      }}>{label}</Button>;
  }

  function preview(mode: ColorMode, title: string) {
    const dark = mode === "dark";
    const src = dark ? darkLogo || logo : logo;
    return (
      <div role="group" aria-label={title} className="flex min-w-0 flex-col gap-2">
        <div className="flex h-5 items-center gap-1 whitespace-nowrap text-label text-fg-subtle">
          {title}
          {dark && <HelpTip content={t("branding.darkLogoHelp")} />}
        </div>
        <span className="branding-logo-preview" data-logo-mode={mode} style={logoSurface(mode)}>
          <img src={src} alt={title} className="app-brand-logo is-custom" />
        </span>
        <div className="flex gap-2">
          {dark && !darkLogo
            ? upload(mode, t("branding.uploadDarkLogo"))
            : upload(mode, t("branding.replaceLogo"), dark ? t("branding.replaceDarkLogo") : t("branding.replaceLightLogo"))}
          {(!dark || darkLogo) && <Button variant="ghost" size="sm" disabled={disabled}
            onClick={() => onChange({ logo: dark ? logo : "", logo_dark: "" })}>
            {dark ? t("branding.removeLogo") : t("branding.restoreDefault")}
          </Button>}
        </div>
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-1.5">
      <label className="text-body" htmlFor="branding-logo" onClick={() => { target.current = "light"; }}>{t("branding.logo")}</label>
      <input hidden id="branding-logo" ref={picker} type="file" disabled={disabled} accept="image/png,image/jpeg,image/webp,image/svg+xml"
        onChange={(event) => {
          pick(event.target.files?.[0], target.current);
          event.target.value = "";
          target.current = "light";
        }} />
      {logo ? (
        <div className="branding-logo-pair">
          {preview("light", t("branding.logoLight"))}
          {preview("dark", t("branding.logoDark"))}
        </div>
      ) : (
        <div className="flex items-center gap-3">
          <span className="branding-logo-preview"><BrandMark logo="" /></span>
          {upload("light", t("branding.uploadLogo"))}
        </div>
      )}
      <span className="text-label text-fg-muted">{t("branding.logoHint")} <HelpTip content={t("branding.logoHelp")} /></span>
      <LogoCropModal file={picked ?? null} mode={pickedMode}
        onCancel={() => setPicked(undefined)}
        onConfirm={(src) => {
          onChange(pickedMode === "dark" ? { logo, logo_dark: src } : { logo: src, logo_dark: "" });
          setPicked(undefined);
        }} />
    </div>
  );
}
