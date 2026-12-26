import { zeronTokens } from "./zeron.generated";

// Preview changes take effect on reload; index.html chooses the mode before modules load.
export const darkPreview = typeof document !== "undefined" && document.documentElement.dataset.theme === "dark";
const semantic = zeronTokens[darkPreview ? "dark" : "light"];

export const colors = {
  primary: semantic["brand"],
  primaryHover: semantic["brand-hover"],
  primaryActive: semantic["brand-active"],
  primarySoft: semantic["info-surface"],
  primaryPale: semantic["info-surface-raised"],
  ink: semantic["fg-default"],
  text: semantic["fg-muted"],
  muted: semantic["fg-subtle"],
  weak: semantic["fg-subtle"],
  border: semantic["border"],
  borderSoft: semantic["border-subtle"],
  controlBorder: semantic["input"],
  canvas: semantic["surface-base"],
  white: semantic["surface-floating"],
  success: semantic["success-strong"],
  successSoft: semantic["success-surface"],
  successText: semantic["fg-success"],
  warning: semantic["warning-strong"],
  warningSoft: semantic["warning-surface-subtle"],
  warningText: semantic["fg-warning"],
  danger: semantic["destructive-action"],
  dangerHover: semantic["destructive-action-hover"],
  dangerSoft: semantic["danger-surface-subtle"],
  dangerText: semantic["fg-danger"],
  chartPrimary: semantic["chart-1"],
  chartSecondary: semantic["chart-2"],
  chartTertiary: semantic["chart-3"],
  chartQuaternary: semantic["chart-4"],
  chartTeal: semantic["chart-5"],
  chartViolet: semantic["chart-6"],
  chartSlate: semantic["chart-7"],
  chartGrid: semantic["border-subtle"],
  chartTick: semantic["fg-subtle"],
} as const;
