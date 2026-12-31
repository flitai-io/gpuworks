import { useTranslation } from "react-i18next";
import type { Branding, BrandingOptions } from "../../api";
import type { ColorMode } from "../../theme/colorMode";
import { themeColorPalette } from "../../theme/themeColor";
import { themeTokens } from "../../theme/themeTokens";
import { HelpTip } from "../../ui-kit/HelpTip";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";

type ThemePalette = NonNullable<ReturnType<typeof themeColorPalette>>;

// The miniature follows the draft even when the viewer has a different personal preference.
function MiniConsole({ mode, palette }: { mode: ColorMode; palette: ThemePalette }) {
  const gray = themeTokens[mode];
  const accent = palette[mode];
  return (
    <svg viewBox="0 0 228 128" className="col-start-1 row-start-1 w-full rounded-lg"
      style={{ background: gray["surface-base"], border: `1px solid ${gray.border}` }}
      fill={gray["fg-subtle"]} strokeLinecap="round">
      <path d="M15 25h23 M15 53h23 M15 67h23" stroke={gray["fg-subtle"]} opacity=".28" strokeWidth="5" />
      <path d="M15 39h23" stroke={accent.brand} strokeWidth="5" />
      <rect x="53" y="13" width="184" height="124" style={{ rx: "var(--radius-lg)" }} fill={gray["surface-floating"]} stroke={gray.border} />
      <path d="M70 31h37" stroke={gray["fg-subtle"]} opacity=".45" strokeWidth="7" />
      <rect x="175" y="24" width="38" height="15" style={{ rx: "var(--radius-sm)" }} fill={accent["primary-action"]} />
      <path d="M69 57h29 M69 75h29 M69 93h29 M69 111h29" stroke={accent["fg-brand"]} strokeWidth="5" />
      <path d="M117 57h65 M117 75h81 M117 93h65 M117 111h81" stroke={gray["fg-subtle"]} opacity=".18" strokeWidth="5" />
    </svg>
  );
}

interface Props {
  value: string;
  colors: string[];
  onChange: (value: string) => void;
  mode: Branding["theme_mode"];
  modes: BrandingOptions["theme_modes"];
  onModeChange: (mode: Branding["theme_mode"]) => void;
  disabled: boolean;
  previewing: boolean;
}

export default function ThemeColorField({ value, colors, onChange, mode, modes, onModeChange, disabled, previewing }: Props) {
  const { t } = useTranslation("settings");
  const { t: modeName } = useTranslation("colorMode");
  const choices = colors?.flatMap((id) => {
    const palette = themeColorPalette(id);
    return palette ? [{ id, palette }] : [];
  });
  const selected = choices?.find(({ id }) => id === value) ?? choices?.[0];
  if (!selected) return null;
  return (
    <div className="flex min-w-0 flex-col gap-2.5">
      <div className="flex items-center gap-3 text-body">
        {t("branding.appearance")}
        <span role="status" className="text-label text-fg-subtle">{previewing && t("branding.previewing")}</span>
      </div>
      <div className="flex w-fit max-w-full flex-wrap items-center gap-x-6 gap-y-3 rounded-xl border border-border p-3">
        <div aria-hidden="true" className="grid w-[228px] max-w-full [&>svg+svg]:[clip-path:polygon(58%_0,100%_0,100%_100%,42%_100%)]">
          {mode !== "dark" && <MiniConsole mode="light" palette={selected.palette} />}
          {(mode === "dark" || mode === "system") && <MiniConsole mode="dark" palette={selected.palette} />}
        </div>
        <div className="flex w-[290px] max-w-full min-w-0 flex-col gap-2.5">
          {modes?.length > 0 && <div className="flex flex-col gap-2">
            <div className="flex items-center gap-1 text-label text-fg-subtle">
              <span id="theme-mode-label">{t("branding.themeMode")}</span>
              <HelpTip content={t("branding.themeModeHelp")} />
            </div>
            {/* Segmented uses tabs. Keep the shared tray with native radios for arrow-key selection. */}
            <div role="radiogroup" aria-labelledby="theme-mode-label" data-segment-list="" className="gap-0.5 rounded-lg bg-surface-raised">
              {modes.map((id) => (
                <label key={id} className="relative flex cursor-pointer items-center rounded-md px-3 text-body whitespace-nowrap text-fg-muted hover:text-fg-default has-checked:bg-surface-floating has-checked:font-medium has-checked:text-fg-default has-checked:shadow-control dark:has-checked:bg-secondary-action-active has-focus-visible:inset-ring-2 has-focus-visible:inset-ring-focus-ring has-disabled:cursor-not-allowed has-disabled:opacity-50">
                  <input type="radio" name="branding-theme-mode" className="absolute inset-0 size-full cursor-[inherit] opacity-0"
                    value={id} checked={id === (mode || "light")} disabled={disabled} onChange={() => onModeChange(id === "light" ? "" : id)} />
                  {modeName(id)}
                </label>
              ))}
            </div>
          </div>}
          <div className="flex flex-col gap-2">
            <div className="flex items-center gap-1 text-label text-fg-subtle">
              <span id="theme-color-label">{t("branding.themeColor")}</span>
              <span className="font-medium text-fg-default">{t(`branding.themeColors.${selected.id}`)}</span>
              <HelpTip content={t("branding.themeColorHelp")} />
            </div>
            <div role="radiogroup" aria-labelledby="theme-color-label" className="flex flex-wrap gap-3">
              {choices.map(({ id, palette }) => {
                const checked = id === selected.id;
                const name = t(`branding.themeColors.${id}`);
                return (
                  <label key={id} title={name} style={{ background: palette.light.brand, color: palette.light["fg-on-brand"] }}
                    className="relative grid size-6 cursor-pointer place-items-center rounded-md outline-offset-2 has-checked:outline-2 has-checked:outline-brand has-focus-visible:inset-ring-2 has-focus-visible:inset-ring-current has-disabled:cursor-not-allowed has-disabled:opacity-50">
                    <input type="radio" name="branding-theme-color" className="absolute inset-0 size-full cursor-[inherit] opacity-0"
                      aria-label={name} value={id} checked={checked} disabled={disabled} onChange={() => onChange(id === colors[0] ? "" : id)} />
                    {checked && <ConsoleIcon.check aria-hidden="true" className="size-4" />}
                  </label>
                );
              })}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
